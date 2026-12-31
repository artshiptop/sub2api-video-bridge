package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (j job) publicError() M {
	if j.code == "" {
		j.code = "task_failed"
	}
	detail := M{"code": j.code, "message": j.message}
	if j.errorType != "" {
		detail["type"] = j.errorType
	}
	return detail
}

func (a *App) render(w http.ResponseWriter, j job, ark, create bool) error {
	if create && j.upstream == "" {
		// 维持创建失败的 HTTP 语义，首次请求和幂等重试都读取已落库的失败原因。
		if j.status == "failed" && j.code != "" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			send(w, M{"error": j.publicError()})
			return nil
		}
		return fail(502, "任务未成功受理，请在视频中心查看资金状态")
	}
	if create && ark {
		send(w, M{"id": j.id})
		return nil
	}
	data := M{"id": j.id, "model": j.model, "status": j.status, "progress": j.progress, "duration": j.seconds, "resolution": j.resolution, "created_at": j.created.Unix(), "updated_at": j.updated.Unix()}
	if ark {
		data["ratio"] = j.ratio
		data["status"] = map[string]string{"submitting": "queued", "queued": "queued", "in_progress": "running", "completed": "succeeded", "failed": "failed"}[j.status]
	} else {
		data["object"] = "video"
		data["aspect_ratio"] = j.ratio
		if j.status == "submitting" {
			data["status"] = "queued"
		}
	}
	if j.status == "completed" && j.payment == "debited" {
		link := a.prefix + "/v1/videos/" + j.id + "/content"
		if ark {
			data["content"] = M{"video_url": link}
		} else {
			data["video_url"] = link
			data["completed_at"] = j.updated.Unix()
		}
	}
	if j.status == "failed" {
		data["error"] = j.publicError()
	}
	send(w, data)
	return nil
}
func (a *App) owned(ctx context.Context, id string, u actor) (job, error) {
	j, e := get(ctx, a.db, id, "")
	if e != nil {
		return j, e
	}
	if j.uid != u.UID || (u.KID != 0 && j.kid != u.KID) {
		return job{}, missing
	}
	return j, nil
}
func (a *App) query(w http.ResponseWriter, r *http.Request, u actor) error {
	j, e := a.owned(r.Context(), r.PathValue("id"), u)
	if e != nil {
		return e
	}
	return a.render(w, j, strings.HasPrefix(r.URL.Path, "/seedance-relay/"), false)
}
func (a *App) content(w http.ResponseWriter, r *http.Request, u actor) error {
	j, e := a.owned(r.Context(), r.PathValue("id"), u)
	if e != nil {
		return e
	}
	return a.serveContent(w, r, j)
}

// 管理员只能从管理面板按本站任务号取片。用户接口始终检查归属，管理员的 Key 也不例外。
func (a *App) adminContent(w http.ResponseWriter, r *http.Request, u actor) error {
	if u.Role != "admin" || u.KID != 0 || r.Header.Get("Authorization") != "" {
		return denied
	}
	j, err := get(r.Context(), a.db, r.PathValue("id"), "")
	if err != nil {
		return err
	}
	// 按请求记录访问，包含播放器的分段请求。审计不记录媒体地址、渠道凭据或原始请求头。
	if err := audit(r.Context(), a.db, u.UID, "order.content", j.id); err != nil {
		return err
	}
	return a.serveContent(w, r, j)
}

func (a *App) serveContent(w http.ResponseWriter, r *http.Request, j job) error {
	ctx := r.Context()
	if j.status != "completed" || j.payment != "debited" {
		return fail(409, "视频暂不可用")
	}
	key, e := a.open("artship", j.channel)
	if e != nil {
		return e
	}
	link, e := a.open("media:"+j.id, j.media)
	if e != nil {
		return e
	}
	res, e := a.provider.Media(ctx, key, j.upstream, link, r.Method, r.Header.Get("Range"))
	if e != nil {
		return fail(502, "暂时无法读取成片，请稍后重试下载")
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 404, 410:
		return fail(410, "成片已过期或不可用")
	case 200, 206, 416:
	default:
		return fail(502, "无法获取视频")
	}
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if v := res.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	if res.StatusCode == 416 {
		w.Header().Del("Content-Length")
	}
	w.Header().Set("Content-Disposition", "inline; filename="+j.id+".mp4")
	w.WriteHeader(res.StatusCode)
	if r.Method != "HEAD" && res.StatusCode != 416 {
		if _, e = io.Copy(w, res.Body); e != nil {
			panic(http.ErrAbortHandler)
		}
	}
	return nil
}
func (a *App) orders(w http.ResponseWriter, r *http.Request, u actor) error {
	q := r.URL.Query()
	admin := strings.HasPrefix(r.URL.Path, "/api/admin/")
	where := "true"
	args := []any{}
	add := func(field string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(" AND o.%s $%d", field, len(args))
	}
	if !admin {
		add("user_id=", u.UID)
	} else if q.Get("review") == "1" {
		where += " AND o.payment IN ('refund_review','debit_review')"
	}
	for _, field := range []string{"model", "status"} {
		if v := q.Get(field); v != "" {
			add(field+"=", v)
		}
	}
	if v := q.Get("id"); v != "" {
		add("id=", v)
	}
	// 仅手工搜索匹配两种编号。轮询和核账刷新始终用 id 精确定位本站订单。
	if v := q.Get("task_id"); v != "" && admin {
		args = append(args, v)
		where += fmt.Sprintf(" AND (o.id=$%d OR o.upstream_id=$%d)", len(args), len(args))
	}
	for _, field := range []string{"key_id", "user_id"} {
		if v := q.Get(field); v != "" {
			id, e := strconv.ParseInt(v, 10, 64)
			if e != nil {
				return invalid
			}
			add(field+"=", id)
		}
	}
	for key, op := range map[string]string{"from": ">=", "to": "<"} {
		if v := q.Get(key); v != "" {
			t, e := time.Parse(time.RFC3339, v)
			if e != nil {
				return invalid
			}
			add("created_at"+op, t)
		}
	}
	limit, offset := 20, 0
	for k, n := range map[string]*int{"limit": &limit, "offset": &offset} {
		if v := q.Get(k); v != "" {
			x, e := strconv.Atoi(v)
			if e != nil || x < 0 || x > 10000000 {
				return invalid
			}
			*n = x
		}
	}
	if limit < 1 || limit > 100 {
		return invalid
	}
	extra := ""
	if admin {
		extra = ",o.upstream_id,o.lease AS review_version,(CASE WHEN o.status='failed' AND NOT o.risk THEN 0 ELSE o.cost END)::text AS cost,o.risk"
	}
	// 只投影允许展示的字段，避免将上游标识、价表快照和媒体地址交给终端用户。
	sql := `WITH page AS (
 SELECT o.id,o.user_id,o.key_id,o.model,o.resolution,o.reference,o.seconds,o.amount::text AS amount,
 (CASE WHEN o.payment='refunded' THEN o.amount ELSE 0 END)::text AS refunded,
 (CASE WHEN o.payment IN ('debited','refunding','refund_review') THEN o.amount ELSE 0 END)::text AS net,
 o.status,o.payment,o.progress,o.message,o.error_code,o.error_type,o.created_at,o.updated_at` + extra + `,
 (SELECT json_agg(json_build_object('operation',operation,'amount',amount::text,'status',status,'created_at',created_at,'ref',ref) ORDER BY created_at) FROM events WHERE order_id=o.id) AS events
 FROM orders o WHERE ` + where + fmt.Sprintf(" ORDER BY o.created_at DESC,o.id LIMIT %d OFFSET %d", limit, offset) + `)
 SELECT coalesce((SELECT json_agg(page) FROM page),'[]'),(SELECT count(*) FROM orders o WHERE ` + where + ")"
	var list json.RawMessage
	var total int64
	if e := a.db.QueryRow(r.Context(), sql, args...).Scan(&list, &total); e != nil {
		return e
	}
	send(w, M{"items": list, "total": total})
	return nil
}
func (a *App) summary(w http.ResponseWriter, r *http.Request, u actor) error {
	var revenue, cost, profit string
	var count, reviews int64
	e := a.db.QueryRow(r.Context(), `WITH totals AS (
 SELECT count(*) AS n,count(*) FILTER(WHERE payment IN ('debit_review','refund_review')) AS reviews,
 coalesce(sum(amount) FILTER(WHERE status='completed' AND payment='debited'),0) AS revenue,
 coalesce(sum(cost) FILTER(WHERE status='completed' OR risk),0) AS cost FROM orders)
 SELECT n,reviews,revenue::text,cost::text,(revenue-cost)::text FROM totals`).Scan(&count, &reviews, &revenue, &cost, &profit)
	if e == nil {
		send(w, M{"count": count, "reviews": reviews, "revenue": revenue, "cost": cost, "profit": profit})
	}
	return e
}
