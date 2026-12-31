package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"sub2api-video-bridge/internal/contract"
)

type job struct {
	id, payment, status, upstream, media, model, resolution, ratio, code, errorType, message, channel string
	uid, kid, lease                                                                                   int64
	seconds, progress, failures                                                                       int
	amount                                                                                            money
	created, updated                                                                                  time.Time
}

const jobSQL = `SELECT id,user_id,key_id,payment,status,upstream_id,media,model,resolution,ratio,error_code,error_type,message,seconds,progress,failures,amount,created_at,updated_at,lease,channel_key FROM orders WHERE id=$1`

func get(ctx context.Context, q querier, id, lock string) (j job, e error) {
	e = q.QueryRow(ctx, jobSQL+lock, id).Scan(&j.id, &j.uid, &j.kid, &j.payment, &j.status, &j.upstream, &j.media, &j.model, &j.resolution, &j.ratio, &j.code, &j.errorType, &j.message, &j.seconds, &j.progress, &j.failures, &j.amount, &j.created, &j.updated, &j.lease, &j.channel)
	if errors.Is(e, pgx.ErrNoRows) {
		e = missing
	}
	return
}
func (a *App) reserve(ctx context.Context, u actor, req contract.Request, nonce string) (j job, created bool, s configRow, err error) {
	fp := digest(string(req.Body))
	err = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		// 同一请求编号串行认领，数据库唯一约束作为最后一道保护。配置和价表更新共用行锁。
		if nonce != "" {
			if _, e := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", fmt.Sprint(u.KID, "/", nonce)); e != nil {
				return e
			}
			var prev, hash string
			e := tx.QueryRow(ctx, "SELECT id,fingerprint FROM orders WHERE key_id=$1 AND nonce=$2", u.KID, nonce).Scan(&prev, &hash)
			if e == nil {
				if hash != fp {
					return fail(409, "同一请求编号的参数不同")
				}
				j, e = get(ctx, tx, prev, "")
				return e
			}
			if !errors.Is(e, pgx.ErrNoRows) {
				return e
			}
		}
		var e error
		s, e = a.config(ctx, tx, "FOR SHARE")
		if e != nil {
			return e
		}
		if !s.selling() {
			return fail(503, "视频服务尚未开放或价表已过期")
		}
		t, e := quote(tx.QueryRow(ctx, tierSQL+" AND t.model=$1 AND resolution=$2 AND reference=$3", req.Model, req.Resolution, req.Reference), s)
		if errors.Is(e, pgx.ErrNoRows) || t.Reason != "" {
			return fail(400, "该模型或价格档位不可用")
		}
		if e != nil {
			return e
		}
		n := decimal.NewFromInt(int64(req.Seconds))
		if t.Unit == "task" {
			n = decimal.NewFromInt(1)
		}
		amount := n.Mul(decimal.RequireFromString(t.Price)).Round(8)
		cost := n.Mul(decimal.RequireFromString(t.Cost)).Round(8)
		if !amount.IsPositive() || amount.GreaterThan(decimal.NewFromInt(100000000)) || req.Seconds > 2147483647 {
			return invalid
		}
		// 同一用户的前一笔扣款可能刚刚完成，按锁内读到的余额预查，最终以原站为准。
		var balance money
		e = tx.QueryRow(ctx, "SELECT u.balance FROM site_users u JOIN keys k ON k.user_id=u.id WHERE u.id=$1 AND k.id=$2 AND k.status='active' AND u.status='active' AND u.deleted_at IS NULL FOR SHARE OF k", u.UID, u.KID).Scan(&balance)
		if errors.Is(e, pgx.ErrNoRows) {
			return denied
		}
		if e != nil {
			return e
		}
		if balance.LessThan(amount) {
			return fail(402, "钱包余额不足")
		}
		snapshot, _ := json.Marshal(M{"tier": t, "purchase": s.Purchase, "sale": s.Sale, "revision": s.Revision})
		id := "task_" + random()
		// 在首次扣款前持久化意图。即使进程随后退出，也只允许核查该笔扣款，不会重扣。
		_, e = tx.Exec(ctx, `INSERT INTO orders(id,user_id,key_id,nonce,fingerprint,model,resolution,reference,seconds,ratio,pricing,amount,cost,payment,status,due,channel_key)
 VALUES($1,$2,$3,nullif($4,''),$5,$6,$7,$8,$9,$10,$11,$12,$13,'pending','submitting',now()+interval '3 min',$14)`, id, u.UID, u.KID, nonce, fp, req.Model, req.Resolution, req.Reference, req.Seconds, req.Ratio, snapshot, amount, cost, s.art)
		if e != nil {
			return e
		}
		j, e = get(ctx, tx, id, "")
		if e != nil {
			return e
		}
		created = true
		return intent(ctx, tx, j, "subtract", digest(s.admin))
	})
	return
}
func ref(id, op string) string { return "vb-" + op + "-" + id }
func intent(ctx context.Context, tx pgx.Tx, j job, op, credential string) error {
	_, e := tx.Exec(ctx, "INSERT INTO events(order_id,operation,amount,status,ref,credential_id) VALUES($1,$2,$3,'pending',$4,$5)", j.id, op, j.amount, ref(j.id, op), credential)
	return e
}
func updateEvent(ctx context.Context, tx pgx.Tx, j job, op, state string) error {
	tag, e := tx.Exec(ctx, "UPDATE events SET status=$1,updated_at=now() WHERE order_id=$2 AND operation=$3 AND status IN ('pending','review')", state, j.id, op)
	if e == nil && tag.RowsAffected() != 1 {
		return stale
	}
	return e
}
func claim(ctx context.Context, tx pgx.Tx, j job) error {
	current, e := get(ctx, tx, j.id, " FOR UPDATE")
	if e != nil {
		return e
	}
	if current.lease != j.lease || current.payment != j.payment || current.status != j.status {
		return stale
	}
	return nil
}
func (a *App) submit(w http.ResponseWriter, r *http.Request, u actor) error {
	if strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/json" {
		return fail(415, "仅支持 JSON")
	}
	body, e := io.ReadAll(r.Body)
	if e != nil {
		return invalid
	}
	nonce := r.Header.Get("Idempotency-Key")
	if len(nonce) > 128 || strings.ContainsRune(nonce, 0) {
		return invalid
	}
	ark := strings.HasPrefix(r.URL.Path, "/seedance-relay/")
	req, e := a.provider.Normalize(body, ark)
	if e != nil {
		return fail(400, "请检查模型、时长、分辨率及素材组合")
	}
	// 单实例按用户分片，仅串行余额预查和扣款，不在数据库事务中等待网络。
	lock := &a.debits[uint64(u.UID)%uint64(len(a.debits))]
	lock.Lock()
	locked := true
	defer func() {
		if locked {
			lock.Unlock()
		}
	}()
	j, fresh, s, e := a.reserve(r.Context(), u, req, nonce)
	if e != nil {
		return e
	}
	if !fresh {
		if j.status == "submitting" {
			return fail(409, "该订单正在提交，请使用相同请求编号稍后重试")
		}
		return a.render(w, j, ark, true)
	}
	// 订单已入库，断开客户端连接不应打断后续扣退及派单。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 130*time.Second)
	defer cancel()
	key, e := a.open("admin", s.admin)
	if e != nil {
		return e
	}
	upstream, e := a.open("artship", s.art)
	if e != nil {
		return e
	}
	if e = a.site.Adjust(ctx, key, j.uid, "subtract", ref(j.id, "subtract"), j.amount); e != nil {
		if e = a.resolve(ctx, j, "check", 0, "", key); e != nil {
			return e
		}
		return fail(503, "未派单，请在视频中心核实扣款状态")
	}
	e = pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		if e := claim(ctx, tx, j); e != nil {
			return e
		}
		if e := updateEvent(ctx, tx, j, "subtract", "confirmed"); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, "UPDATE orders SET payment='debited',updated_at=now(),due=now()+interval '3 min' WHERE id=$1", j.id)
		return e
	})
	if e != nil {
		return e
	}
	lock.Unlock()
	locked = false
	j.payment = "debited"
	result, submitErr := a.provider.Submit(ctx, upstream, req)
	if submitErr != nil {
		result = contract.Result{Status: "failed", Code: "submit_failed", Message: "未能确认任务受理"}
		if errors.Is(submitErr, contract.ErrRejected) {
			result.Message = "提交被拒绝"
		}
		applyTaskError(&result, submitErr)
	}
	if e = a.saveResult(ctx, j, result, submitErr != nil && !errors.Is(submitErr, contract.ErrRejected)); e != nil {
		return e
	}
	j, e = get(ctx, a.db, j.id, "")
	if e != nil {
		return e
	}
	return a.render(w, j, ark, true)
}

// 失败说明和财务判定分开，公开字段不能影响拒单分类、轮询重试次数或退款。
func applyTaskError(r *contract.Result, err error) {
	var detail *contract.TaskError
	if !errors.As(err, &detail) {
		return
	}
	if detail.Code != "" {
		r.Code = detail.Code
	}
	r.ErrorType = detail.Type
	if detail.Message != "" {
		r.Message = detail.Message
	}
}

func (a *App) saveResult(ctx context.Context, j job, res contract.Result, risk bool) error {
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		if e := claim(ctx, tx, j); e != nil {
			return e
		}
		if j.payment != "debited" || (j.status != "submitting" && j.status != "queued" && j.status != "in_progress") {
			return stale
		}
		if j.upstream != "" && res.ID != j.upstream {
			return stale
		}
		var due any = time.Now().Add(10 * time.Second)
		pay := "debited"
		switch res.Status {
		case "failed":
			pay = "refunding"
			due = time.Now()
			if e := intent(ctx, tx, j, "add", ""); e != nil {
				return e
			}
		case "completed":
			if res.URL == "" {
				return invalid
			}
			res.URL = a.seal("media:"+j.id, res.URL)
			due = nil
		case "queued", "in_progress":
		default:
			return invalid
		}
		_, e := tx.Exec(ctx, `UPDATE orders SET status=$1,payment=$2,progress=$3,upstream_id=$4,media=$5,message=$6,error_code=$7,due=$8,failures=0,updated_at=now(),risk=$9,error_type=$10 WHERE id=$11`, res.Status, pay, res.Progress, res.ID, res.URL, res.Message, res.Code, due, risk, res.ErrorType, j.id)
		return e
	})
}

// resolve 只依据明确入账证据或管理员决定结算。已扣款但尚未发单的异常订单原路退回。
func (a *App) resolve(ctx context.Context, j job, action string, actorID int64, reason, key string) error {
	debit := j.payment == "pending" || j.payment == "debit_review"
	op := "add"
	if debit {
		op = "subtract"
	}
	confirmed := action == "confirm"
	if action == "check" {
		confirmed = a.site.Confirm(ctx, key, j.uid, op, ref(j.id, op), j.amount)
	}
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		if e := claim(ctx, tx, j); e != nil {
			return e
		}
		pay, state, msg := "refund_review", "review", j.message
		var due any
		if debit {
			pay = "debit_review"
			msg = "扣款待核实"
		}
		switch {
		case confirmed && debit:
			pay, state, msg = "refunding", "confirmed", "提交中断"
			due = time.Now()
			if e := intent(ctx, tx, j, "add", ""); e != nil {
				return e
			}
		case confirmed:
			pay, state, msg = "refunded", "confirmed", j.message

		case action == "not_applied" && debit:
			pay, state, msg = "rejected", "rejected", "原站未扣款"
		case action == "not_applied":
			pay, state, msg = "refunding", "pending", j.message
			due = time.Now()
		}
		if e := updateEvent(ctx, tx, j, op, state); e != nil {
			return e
		}
		_, e := tx.Exec(ctx, "UPDATE orders SET payment=$1,status='failed',message=$2,due=$3,updated_at=now(),lease=lease+1 WHERE id=$4", pay, msg, due, j.id)
		if e != nil {
			return e
		}
		return audit(ctx, tx, actorID, "wallet:"+op+":"+action, j.id+" "+reason)
	})
}
func (a *App) reconcile(w http.ResponseWriter, r *http.Request, u actor) error {
	var in struct {
		Action, Reason, Payment string
		Version                 *int64 `json:"review_version"`
	}
	if decode(r, &in) != nil || len(in.Reason) > 500 || (in.Action != "check" && ((in.Action != "confirm" && in.Action != "not_applied") || strings.TrimSpace(in.Reason) == "")) {
		return invalid
	}
	ctx := r.Context()
	j, e := get(ctx, a.db, r.PathValue("id"), "")
	if e != nil {
		return e
	}
	// 操作必须对应管理员打开的同一资金阶段，过期页面不能确认下一笔退款。
	if in.Version == nil || *in.Version != j.lease || in.Payment != j.payment || (j.payment != "debit_review" && j.payment != "refund_review") {
		return stale
	}
	s, e := a.config(ctx, a.db, "")
	if e != nil {
		return e
	}
	key, e := a.open("admin", s.admin)
	if e != nil {
		return e
	}
	// 人工判定仍须尊重原站已有的入账证据。尤其是换钥后，不能沿用旧身份的幂等假设。
	if in.Action == "not_applied" {
		op := "add"
		if j.payment == "debit_review" {
			op = "subtract"
		}
		if a.site.Confirm(ctx, key, j.uid, op, ref(j.id, op), j.amount) {
			return fail(409, "原站已有匹配流水，刷新后请核查原站流水")
		}
	}
	if e = a.resolve(ctx, j, in.Action, u.UID, in.Reason, key); e == nil {
		send(w, M{"ok": true})
	}
	return e
}
func (a *App) process(ctx context.Context) (bool, error) {
	// 到期任务用行锁领取，租约版本阻止旧查询覆盖后来的终态。
	var id string
	var lease int64
	err := a.db.QueryRow(ctx, `UPDATE orders SET due=now()+interval '2 min',lease=lease+1 WHERE id=(
 SELECT id FROM orders WHERE due<=now() ORDER BY due FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING id,lease`).Scan(&id, &lease)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	j, e := get(ctx, a.db, id, "")
	if e != nil {
		return true, e
	}
	if j.lease != lease {
		return true, stale
	}
	s, e := a.config(ctx, a.db, "")
	if e != nil {
		return true, e
	}
	key, e := a.open("admin", s.admin)
	if e != nil {
		return true, e
	}
	switch j.payment {
	case "pending":
		return true, a.resolve(ctx, j, "check", 0, "", key)
	case "refunding":
		// 在发送加款前持久化“已尝试”。若进程在 HTTP 应答前崩溃，恢复时仅查账。
		tag, e := a.db.Exec(ctx, "UPDATE events SET status='review',credential_id=$2,updated_at=now() WHERE order_id=$1 AND operation='add' AND status='pending' AND EXISTS(SELECT FROM orders WHERE id=$1 AND lease=$3 AND payment='refunding')", id, digest(s.admin), j.lease)
		if e != nil {
			return true, e
		}
		if tag.RowsAffected() == 1 && a.site.Adjust(ctx, key, j.uid, "add", ref(id, "add"), j.amount) == nil {
			return true, a.resolve(ctx, j, "confirm", 0, "", key)
		}
		return true, a.resolve(ctx, j, "check", 0, "", key)
	case "debited":
		if j.status == "submitting" || time.Since(j.created) >= 24*time.Hour {
			return true, a.saveResult(ctx, j, contract.Result{ID: j.upstream, Status: "failed", Code: "task_failed", Message: "任务超时或提交中断"}, true)
		}
		channel, e := a.open("artship", j.channel)
		if e != nil {
			return true, e
		}
		result, e := a.provider.Poll(ctx, channel, j.upstream)
		if e != nil {
			if j.failures+1 >= 20 {
				failure := contract.Result{ID: j.upstream, Status: "failed", Code: "task_failed", Message: "连续查询失败"}
				applyTaskError(&failure, e)
				return true, a.saveResult(ctx, j, failure, true)
			}
			_, e = a.db.Exec(ctx, `UPDATE orders SET failures=failures+1,due=now()+interval '30 sec' WHERE id=$1 AND lease=$2 AND status IN ('queued','in_progress')`, id, j.lease)
			return true, e
		}
		return true, a.saveResult(ctx, j, result, false)
	}
	return true, stale
}
func (a *App) Run(ctx context.Context) {
	for i := 0; i < 4; i++ {
		go func() {
			for ctx.Err() == nil {
				ran, e := a.process(ctx)
				if e != nil && ctx.Err() == nil {
					log.Printf("后台订单处理需复核 (%T)", e)
				}
				if !ran || e != nil {
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
			}
		}()
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		a.sessions.Range(func(k, v any) bool {
			if time.Since(v.(session).Created) > sessionTTL {
				a.sessions.Delete(k)
			}
			return true
		})
		tag, e := a.db.Exec(ctx, "UPDATE settings SET next_sync=now()+interval '15 min' WHERE next_sync<=now() AND artship_key<>''")
		if e == nil && tag.RowsAffected() == 1 {
			if err := a.syncCatalog(ctx, 0); err != nil {
				log.Printf("目录同步未完成 (%T)", err)
			}
		}
	}
}
