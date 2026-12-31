package platform

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/shopspring/decimal"
)

func TestLostResponseStopsAfterOneAdjustment(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			io.WriteString(w, `{"code":0,"data":{"id":1,"status":"active"}}`)
			return
		}
		calls.Add(1)
		if r.Header.Get("Idempotency-Key") != "operation" {
			t.Error("缺少操作号")
		}
		io.Copy(io.Discard, r.Body)
		// 已接收完整调账请求，在回写响应之前切断连接，模拟原站状态未知。
		conn, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		conn.Close()
	}))
	defer srv.Close()
	s := Sub2API{srv.URL}
	ctx := context.Background()
	if _, e := s.Profile(ctx, "profile"); e != nil {
		t.Fatal(e)
	}
	if s.Adjust(ctx, "test", 1, "subtract", "operation", decimal.NewFromInt(2)) == nil || calls.Load() != 1 {
		t.Fatalf("未知结果或重复扣款，次数 %d", calls.Load())
	}
}
func TestVerifyLedger(t *testing.T) {
	var pages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "test" || r.Header.Get("Authorization") != "" {
			t.Error("核账凭据错误")
		}
		pages.Add(1)
		if r.URL.Query().Get("page") == "1" {
			io.WriteString(w, `{"code":0,"data":{"pages":2,"items":[{"notes":"abc","used_by":2,"type":"admin_balance","status":"used","value":2}]}}`)
			return
		}
		io.WriteString(w, `{"code":0,"data":{"pages":2,"items":[{"notes":"abc","used_by":1,"type":"admin_balance","status":"used","value":-2}]}}`)
	}))
	defer srv.Close()
	s := Sub2API{srv.URL}
	for _, tc := range []struct {
		op, ref string
		n       int64
		ok      bool
	}{{"subtract", "abc", 2, true}, {"add", "abc", 2, false}, {"subtract", "abc", 1, false}, {"subtract", "ab", 2, false}} {
		if got := s.Confirm(context.Background(), "test", 1, tc.op, tc.ref, decimal.NewFromInt(tc.n)); got != tc.ok {
			t.Error("流水匹配错误", tc)
		}
	}
	if pages.Load() != 8 {
		t.Error("分页核对错误")
	}
}
func TestInvalidResponses(t *testing.T) {
	for _, body := range []string{`{"code":0,"data":{"id":1}}{}`, `{"code":500,"data":{"id":1}}`, `{"code":0,"data":{"id":2}}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) }))
		s := Sub2API{srv.URL}
		if s.Adjust(context.Background(), "test", 1, "add", "operation", decimal.NewFromInt(1)) == nil {
			t.Error("误判成功")
		}
		srv.Close()
	}
}
