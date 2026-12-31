package core

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
	"sub2api-video-bridge/internal/contract"
)

type configRow struct {
	Enabled    bool       `json:"enabled"`
	Safe       bool       `json:"rebate_safe"`
	Purchase   string     `json:"purchase_multiplier"`
	Sale       string     `json:"sale_multiplier"`
	Art        bool       `json:"has_artship_key"`
	Admin      bool       `json:"has_admin_key"`
	Last       *time.Time `json:"last_sync"`
	Error      string     `json:"sync_error"`
	Revision   int64      `json:"revision"`
	Sellable   int        `json:"sellable_count"`
	art, admin string
}
type settingsInput struct {
	Revision *int64 `json:"revision"`
	Enabled  bool   `json:"enabled"`
	Safe     bool   `json:"rebate_safe"`
	Purchase string `json:"purchase_multiplier"`
	Sale     string `json:"sale_multiplier"`
	Art      string `json:"artship_key"`
	Admin    string `json:"admin_key"`
}

func (a *App) config(ctx context.Context, q querier, lock string) (configRow, error) {
	var s configRow
	err := q.QueryRow(ctx, `SELECT enabled,rebate_safe,purchase_multiplier::text,sale_multiplier::text,artship_key,admin_key,last_sync,sync_error,revision FROM settings WHERE singleton `+lock).Scan(&s.Enabled, &s.Safe, &s.Purchase, &s.Sale, &s.art, &s.admin, &s.Last, &s.Error, &s.Revision)
	s.Art = s.art != ""
	s.Admin = s.admin != ""
	return s, err
}

var number = regexp.MustCompile(`^[0-9]{1,7}(\.[0-9]{1,8})?$`)

func positive(s string) bool {
	return number.MatchString(s) && decimal.RequireFromString(s).IsPositive()
}
func (s configRow) fresh() bool { return s.Last != nil && time.Since(*s.Last) < 24*time.Hour }
func (s configRow) selling() bool {
	return s.Enabled && s.Safe && s.Admin && s.Art && s.fresh() && positive(s.Purchase) && positive(s.Sale)
}
func (a *App) settings(w http.ResponseWriter, r *http.Request, u actor) error {
	ctx := r.Context()
	if r.Method != "POST" {
		var s configRow
		err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			var e error
			s, e = a.config(ctx, tx, "FOR SHARE")
			if e != nil {
				return e
			}
			rows, e := tx.Query(ctx, tierSQL)
			if e != nil {
				return e
			}
			defer rows.Close()
			for rows.Next() {
				t, e := quote(rows, s)
				if e != nil {
					return e
				}
				if t.Reason == "" {
					s.Sellable++
				}
			}
			return rows.Err()
		})
		if err == nil {
			send(w, s)
		}
		return err
	}
	var in settingsInput
	if decode(r, &in) != nil || !positive(in.Purchase) || !positive(in.Sale) || len(in.Art) > 1024 || len(in.Admin) > 1024 || strings.ContainsAny(in.Art+in.Admin, " \r\n\t") {
		return invalid
	}
	// 在加锁前检查，避免原站网络延迟阻塞下单。事务内再核对版本，防止检查期间密钥被替换。
	// 暂停、排障和保存未启用的配置不依赖原站管理接口可用性。
	if in.Enabled {
		current, err := a.config(ctx, a.db, "")
		if err != nil {
			return err
		}
		if in.Revision == nil || *in.Revision != current.Revision {
			return stale
		}
		if !in.Safe || !current.fresh() || in.Art != "" {
			return fail(409, "请先确认返佣风险并同步价格，再开启接单")
		}
		if !current.Enabled || in.Admin != "" {
			key := in.Admin
			if key == "" {
				key, err = a.open("admin", current.admin)
				if err != nil {
					return err
				}
			}
			if err = a.site.CheckBalanceHistory(ctx, key, u.UID); err != nil {
				return fail(502, "未保存设置：无法读取原站余额流水，请检查管理密钥、users.balance.read 权限及原站接口")
			}
		}
	}
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		s, e := a.config(ctx, tx, "FOR UPDATE")
		if e != nil {
			return e
		}
		if in.Revision == nil || *in.Revision != s.Revision {
			return stale
		}
		// 管理密钥失效时必须允许轮换以继续查账。更换不会重放任何待核账的操作。
		if in.Art != "" {
			var pending bool
			if e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM orders WHERE due IS NOT NULL OR payment LIKE '%review')").Scan(&pending); e != nil {
				return e
			}
			if pending {
				return fail(409, "请先结清未完成订单再更换渠道密钥")
			}
		}
		if in.Art != "" {
			s.art = a.seal("artship", in.Art)
			s.Last = nil
		}
		if in.Admin != "" {
			s.admin = a.seal("admin", in.Admin)
		}
		if s.art == "" || s.admin == "" {
			return fail(400, "请填写两项接入密钥")
		}
		if in.Enabled && (!in.Safe || !s.fresh()) {
			return fail(409, "请先确认返佣风险并同步价格，再开启接单")
		}
		_, e = tx.Exec(ctx, `UPDATE settings SET enabled=$1,rebate_safe=$2,purchase_multiplier=$3,sale_multiplier=$4,artship_key=$5,admin_key=$6,last_sync=$7,revision=revision+1,next_sync=CASE WHEN $7::timestamptz IS NULL THEN now() ELSE next_sync END`, in.Enabled, in.Safe, in.Purchase, in.Sale, s.art, s.admin, s.Last)
		if e != nil {
			return e
		}
		info, _ := json.Marshal(M{"enabled": in.Enabled, "safe": in.Safe, "purchase": in.Purchase, "sale": in.Sale, "channel_changed": in.Art != "", "admin_changed": in.Admin != ""})
		return audit(ctx, tx, u.UID, "settings", string(info))
	})
	if err == nil {
		send(w, M{"ok": true})
	}
	return err
}
func (a *App) syncPrices(w http.ResponseWriter, r *http.Request, u actor) error {
	if err := a.syncCatalog(r.Context(), u.UID); err != nil {
		return err
	}
	send(w, M{"ok": true})
	return nil
}
func (a *App) syncCatalog(ctx context.Context, uid int64) error {
	s, err := a.config(ctx, a.db, "")
	if err != nil {
		return err
	}
	if !s.Art {
		return fail(409, "请先保存渠道密钥")
	}
	key, err := a.open("artship", s.art)
	if err != nil {
		return err
	}
	call, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	list, fetchErr := a.provider.Catalog(call, key)
	// 传输失败可以短暂使用旧快照；成功返回空目录则必须立即下架全部模型。
	if fetchErr != nil {
		const msg = "同步失败，请核对渠道密钥、模型权限及价表格式"
		if _, e := a.db.Exec(ctx, "UPDATE settings SET sync_error=$1,next_sync=now()+interval '15 min' WHERE revision=$2", msg, s.Revision); e != nil {
			return e
		}
		return fail(502, msg)
	}
	return pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		tag, e := tx.Exec(ctx, "UPDATE settings SET last_sync=now(),next_sync=now()+interval '15 min',sync_error='',revision=revision+1 WHERE revision=$1", s.Revision)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return stale
		}
		if _, e = tx.Exec(ctx, "UPDATE tiers SET available=false"); e != nil {
			return e
		}
		for _, t := range list {
			if !positive(t.Price) {
				return invalid
			}
			_, e = tx.Exec(ctx, `INSERT INTO tiers(model,resolution,reference,unit,base_price,duration) VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(model,resolution,reference) DO UPDATE SET available=true,duration=excluded.duration,unit=excluded.unit,base_price=excluded.base_price,
 enabled=CASE WHEN tiers.unit=excluded.unit THEN tiers.enabled ELSE false END`, t.Model, t.Resolution, t.Reference, t.Unit, t.Price, t.Duration)
			if e != nil {
				return e
			}
		}
		return audit(ctx, tx, uid, "sync", "更新模型价表")
	})
}

type tier struct {
	contract.Tier
	Base    string `json:"base_price"`
	Fixed   string `json:"fixed_price"`
	Markup  string `json:"model_multiplier"`
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason"`
	Cost    string `json:"cost"`
}

const tierSQL = `SELECT t.model,resolution,reference,unit,base_price::text,coalesce(fixed_price::text,''),coalesce(m.multiplier::text,''),t.enabled,t.duration FROM tiers t LEFT JOIN markups m ON t.model=m.model WHERE available`

func quote(row pgx.Row, s configRow) (tier, error) {
	var t tier
	if e := row.Scan(&t.Model, &t.Resolution, &t.Reference, &t.Unit, &t.Base, &t.Fixed, &t.Markup, &t.Enabled, &t.Duration); e != nil {
		return t, e
	}
	mult := s.Sale
	if t.Markup != "" {
		mult = t.Markup
	}
	cost := decimal.RequireFromString(t.Base).Mul(decimal.RequireFromString(s.Purchase))
	price := cost.Mul(decimal.RequireFromString(mult)).Round(8)
	if t.Fixed != "" {
		price = decimal.RequireFromString(t.Fixed)
	}
	t.Cost = cost.String()
	t.Price = price.String()
	switch {
	case !t.Enabled:
		t.Reason = "站长已暂停"
	case !s.fresh():
		t.Reason = "价表已过期"
	case !cost.IsPositive() || !price.IsPositive():
		t.Reason = "无有效价格"
	case price.LessThan(cost):
		t.Reason = "零售价低于采购价"
	}
	return t, nil
}
func (a *App) prices(w http.ResponseWriter, r *http.Request, u actor) error {
	ctx := r.Context()
	if r.Method == "POST" {
		var in struct {
			Revision   *int64 `json:"revision"`
			Model      string `json:"model"`
			Resolution string `json:"resolution"`
			Reference  bool   `json:"reference"`
			Fixed      string `json:"fixed_price"`
			Markup     string `json:"model_multiplier"`
			Enabled    bool   `json:"enabled"`
		}
		if decode(r, &in) != nil || (in.Fixed != "" && !positive(in.Fixed)) || (in.Markup != "" && !positive(in.Markup)) {
			return invalid
		}
		err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
			// 刷新目录可能改变计价单位，旧页面不能直接把原固定价重新上架。
			tag, e := tx.Exec(ctx, "UPDATE settings SET revision=revision+1 WHERE revision=$1", in.Revision)
			if e != nil {
				return e
			}
			if tag.RowsAffected() != 1 {
				return stale
			}
			tag, e = tx.Exec(ctx, "UPDATE tiers SET fixed_price=nullif($1,'')::numeric,enabled=$2 WHERE model=$3 AND resolution=$4 AND reference=$5 AND available", in.Fixed, in.Enabled, in.Model, in.Resolution, in.Reference)
			if e != nil {
				return e
			}
			if tag.RowsAffected() != 1 {
				return missing
			}
			_, e = tx.Exec(ctx, "INSERT INTO markups VALUES($1,nullif($2,'')::numeric) ON CONFLICT(model) DO UPDATE SET multiplier=excluded.multiplier", in.Model, in.Markup)
			if e != nil {
				return e
			}
			info, _ := json.Marshal(in)
			return audit(ctx, tx, u.UID, "price", string(info))
		})
		if err == nil {
			send(w, M{"ok": true})
		}
		return err
	}
	admin := r.URL.Path == "/api/admin/prices"
	models := r.URL.Path == "/v1/models"
	items := []any{}
	var version int64
	seen := map[string]bool{}
	err := pgx.BeginFunc(ctx, a.db, func(tx pgx.Tx) error {
		s, e := a.config(ctx, tx, "FOR SHARE")
		if e != nil {
			return e
		}
		version = s.Revision
		rows, e := tx.Query(ctx, tierSQL+" ORDER BY t.model,resolution,reference")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			t, e := quote(rows, s)
			if e != nil {
				return e
			}
			if admin {
				items = append(items, t)
				continue
			}
			if !s.selling() || t.Reason != "" {
				continue
			}
			if models {
				if !seen[t.Model] {
					seen[t.Model] = true
					items = append(items, M{"id": t.Model, "object": "model", "owned_by": "site"})
				}
			} else {
				items = append(items, t.Tier)
			}
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	if models {
		send(w, M{"object": "list", "data": items})
	} else if admin {
		send(w, M{"revision": version, "items": items})
	} else {
		send(w, M{"items": items})
	}
	return nil
}
