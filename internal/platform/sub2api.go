// Package platform 提供原站登录和按订单调账。仅接受配置指定的原站，不跟随重定向。
package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/shopspring/decimal"
)

type Sub2API struct{ URL string }

var client = &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var unavailable = errors.New("原站未返回可核实的结果")

func (s Sub2API) do(ctx context.Context, path, token, key, ref string, payload any, out any) error {
	method := "GET"
	var body []byte
	if payload != nil {
		method = "POST"
		body, _ = json.Marshal(payload)
	}
	r, err := http.NewRequestWithContext(ctx, method, s.URL+"/api/v1"+path, bytes.NewReader(body))
	if err != nil {
		return unavailable
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	} else if key != "" {
		r.Header.Set("x-api-key", key)
	} else {
		return unavailable
	}
	if ref != "" {
		// Idempotency-Key 会让 Transport 在复用连接断开时自动重放可回卷的 POST。
		// 余额与幂等响应可能分步落库，丢失应答只能查账。
		r.GetBody = nil
		r.Header.Set("Idempotency-Key", ref)
	}
	r.Header.Set("Content-Type", "application/json")
	res, err := client.Do(r)
	if err != nil {
		return unavailable
	}
	defer res.Body.Close()
	var env struct {
		Code *int
		Data json.RawMessage
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit || res.StatusCode != 200 || json.Unmarshal(raw, &env) != nil || env.Code == nil || *env.Code != 0 || json.Unmarshal(env.Data, out) != nil {
		return unavailable
	}
	return nil
}
func (s Sub2API) Profile(ctx context.Context, token string) (int64, error) {
	var p struct {
		ID     int64
		Status string
	}
	if token == "" || s.do(ctx, "/user/profile", token, "", "", nil, &p) != nil || p.Status != "active" || p.ID <= 0 {
		return 0, unavailable
	}
	return p.ID, nil
}
func (s Sub2API) Adjust(ctx context.Context, key string, uid int64, op, ref string, amt decimal.Decimal) error {
	if uid <= 0 || ref == "" || !amt.IsPositive() || (op != "subtract" && op != "add") {
		return unavailable
	}
	var v struct{ ID int64 }
	data := map[string]any{"operation": op, "balance": json.Number(amt.String()), "notes": ref}
	if s.do(ctx, fmt.Sprintf("/admin/users/%d/balance", uid), "", key, ref, data, &v) != nil || v.ID != uid {
		return unavailable
	}
	return nil
}

type balancePage struct {
	Pages int
	Items []struct {
		UsedBy              int64 `json:"used_by"`
		Notes, Status, Type string
		Value               decimal.Decimal
	}
}

func (s Sub2API) history(ctx context.Context, key string, uid int64, page, size int) (balancePage, error) {
	var data balancePage
	path := fmt.Sprintf("/admin/users/%d/balance-history?type=admin_balance&page=%d&page_size=%d", uid, page, size)
	err := s.do(ctx, path, "", key, "", nil, &data)
	return data, err
}

// 只查当前管理员本人第一条调账记录。允许空列表，拒绝缺少分页字段的成功响应。
// 读权限无法证明写权限，不能通过真实调账来试探。
func (s Sub2API) CheckBalanceHistory(ctx context.Context, key string, uid int64) error {
	data, err := s.history(ctx, key, uid, 1, 1)
	if err != nil || data.Pages < 1 || data.Items == nil {
		return unavailable
	}
	return nil
}

// 缺失流水不证明未执行。超出核对窗口、匹配不完整或原站不可用时交给站长核实。
func (s Sub2API) Confirm(ctx context.Context, key string, uid int64, op, ref string, amt decimal.Decimal) bool {
	if op == "subtract" {
		amt = amt.Neg()
	}
	for page := 1; page <= 10; page++ {
		data, err := s.history(ctx, key, uid, page, 100)
		if err != nil {
			return false
		}
		for _, v := range data.Items {
			if v.Notes == ref && v.UsedBy == uid && v.Type == "admin_balance" && v.Status == "used" && v.Value.Equal(amt) {
				return true
			}
		}
		if page >= data.Pages {
			break
		}
	}
	return false
}
