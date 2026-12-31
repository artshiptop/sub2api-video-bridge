//go:build integration

package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"sub2api-video-bridge/internal/artship"
	"sub2api-video-bridge/internal/contract"
)

// 只在本次测试新建的容器内操作，不能从外部传入已有站点或 DSN。
func database(t *testing.T) string {
	t.Helper()
	docker := func(args ...string) string {
		b, e := exec.Command("docker", args...).Output()
		if e != nil {
			t.Fatal("Docker 操作失败", args[0], e)
		}
		return strings.TrimSpace(string(b))
	}
	const init = `umask 077
head -c 32 /dev/urandom | base64 > /tmp/password
initdb -D /tmp/db -U postgres --auth-local=trust --auth-host=scram-sha-256 --pwfile=/tmp/password >/dev/null
echo 'host all all all scram-sha-256' >> /tmp/db/pg_hba.conf
exec postgres -D /tmp/db -h '*'`
	cid := docker("run", "--rm", "-d", "--tmpfs", "/tmp", "-p", "127.0.0.1::5432", "--user", "postgres", "--entrypoint", "/bin/sh", "postgres:16-alpine", "-ec", init)
	t.Cleanup(func() { docker("rm", "-f", cid) })
	addr := docker("port", cid, "5432/tcp")
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatal("必须仅绑定回环地址")
	}
	dsn := fmt.Sprintf("host=127.0.0.1 port=%s user=postgres password=%s dbname=postgres sslmode=disable", strings.TrimPrefix(addr, "127.0.0.1:"), docker("exec", cid, "cat", "/tmp/password"))
	ctx := context.Background()
	db, e := pgxpool.New(ctx, dsn)
	if e != nil {
		t.Fatal("测试库配置错误")
	}
	defer db.Close()
	for i := 0; i < 100 && db.Ping(ctx) != nil; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	_, e = db.Exec(ctx, `CREATE SCHEMA video_bridge;
 CREATE TABLE video_bridge.site_users(id bigint primary key,status text,role text,deleted_at timestamptz,balance numeric);
 INSERT INTO video_bridge.site_users VALUES(1,'active','admin',null,0),(2,'active','user',null,10),(3,'active','user',null,2);
 CREATE TABLE video_bridge.history(ref text primary key, amount numeric);`)
	if e != nil {
		t.Fatal("测试库初始化失败")
	}
	return dsn
}

type videos struct {
	contract.Provider
	calls atomic.Int32
}

func (v *videos) Catalog(context.Context, string) ([]contract.Tier, error) {
	return []contract.Tier{
		{Model: "seedance-2.5", Resolution: "720p", Unit: "second", Price: "0.4", Duration: "4–30 秒"},
		{Model: "seedance-2.5", Resolution: "720p", Unit: "second", Price: "0.6", Reference: true},
		{Model: "seedance-2.5-eco", Resolution: "720p", Unit: "task", Price: "0.5"},
	}, nil
}
func (v *videos) Submit(_ context.Context, _ string, r contract.Request) (contract.Result, error) {
	v.calls.Add(1)
	if bytes.Contains(r.Body, []byte("refuse")) {
		return contract.Result{}, &contract.TaskError{Cause: contract.ErrRejected, Code: "bad_input", Type: "invalid_request", Message: "Unsupported file format"}
	}
	if bytes.Contains(r.Body, []byte("lost")) {
		return contract.Result{}, io.ErrUnexpectedEOF
	}
	id := "upstream_"
	if r.Reference {
		id = "failed_"
	}
	return contract.Result{ID: id + random(), Status: "queued"}, nil
}
func (v *videos) Poll(_ context.Context, _, id string) (contract.Result, error) {
	if strings.HasPrefix(id, "failed_") {
		return contract.Result{ID: id, Status: "failed", Code: "image_copyright", ErrorType: "artship_video_error", Message: "Try different image."}, nil
	}
	if id == "unknown" {
		return contract.Result{}, io.ErrUnexpectedEOF
	}
	return contract.Result{ID: id, Status: "completed", Progress: 100, URL: "private"}, nil
}
func (v *videos) Media(_ context.Context, key, _, link, method, rg string) (*http.Response, error) {
	if link != "private" || key != "original" {
		return nil, errors.New("凭据版本错误")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/", nil)
	r.Header.Set("Range", rg)
	http.ServeContent(w, r, "clip.mp4", time.Time{}, strings.NewReader("0123456789"))
	return w.Result(), nil
}

const videoPath = "/v1/videos"
const arkPath = "/seedance-relay/api/v3/contents/generations/tasks"
const plain = `{"model":"seedance-2.5","prompt":"lake"}`
const reference = `{"model":"seedance-2.5","content":[{"type":"text","text":"sea"},{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.org/v"}}]}`

func TestBridge(t *testing.T) {
	ctx := context.Background()
	var app *App
	var adjustments atomic.Int32
	var historyOffline atomic.Bool
	// 两种故障分别模拟已执行但丢应答、没有执行且无法判明。
	var lost, offline atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/user/profile" {
			id := map[string]int{"Bearer manager": 1, "Bearer alice": 2, "Bearer bob": 3}[r.Header.Get("Authorization")]
			send(w, M{"code": 0, "data": M{"id": id, "status": "active"}})
			return
		}
		if r.Header.Get("x-api-key") == "" {
			w.WriteHeader(401)
			return
		}
		var uid int64
		fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/", &uid)
		if r.Method == "GET" {
			if historyOffline.Load() || r.Header.Get("x-api-key") == "unreadable" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var items json.RawMessage
			if e := app.db.QueryRow(ctx, `SELECT coalesce(json_agg(json_build_object('used_by',$1::bigint,'notes',ref,'type','admin_balance','status','used','value',amount)),'[]') FROM history`, uid).Scan(&items); e != nil {
				t.Error(e)
			}
			send(w, M{"code": 0, "data": M{"pages": 1, "items": items}})
			return
		}
		adjustments.Add(1)
		var in struct {
			Operation, Notes string
			Balance          money
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Notes != r.Header.Get("Idempotency-Key") {
			t.Error("调账参数不符")
		}
		if offline.Load() {
			w.WriteHeader(500)
			return
		}
		if in.Operation == "subtract" {
			in.Balance = in.Balance.Neg()
		} else if in.Operation != "add" {
			t.Error("操作错误")
		}
		_, e := app.db.Exec(ctx, `WITH h AS (INSERT INTO history VALUES ($1,$2) RETURNING amount) UPDATE site_users SET balance=balance+h.amount FROM h WHERE id=$3`, in.Notes, in.Balance, uid)
		if e != nil {
			t.Error(e)
		}
		if lost.Load() {
			w.WriteHeader(500)
			return
		}
		send(w, M{"code": 0, "data": M{"id": uid}})
	}))
	defer site.Close()
	provider := &videos{Provider: artship.New()}
	cfg := Config{DB: database(t), Public: "https://site.example/video", Site: site.URL, Master: strings.Repeat("a", 64)}
	open := func() *App {
		a, e := New(ctx, cfg, provider, fstest.MapFS{})
		if e != nil {
			t.Fatal(e)
		}
		if e = a.Migrate(ctx); e != nil {
			t.Fatal(e)
		}
		return a
	}
	app = open()
	defer func() { app.Close() }()
	h := app.Handler()
	sql := func(q string, args ...any) {
		t.Helper()
		if _, e := app.db.Exec(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	assertSQL := func(q string) {
		t.Helper()
		var ok bool
		if e := app.db.QueryRow(ctx, "SELECT "+q).Scan(&ok); e != nil || !ok {
			t.Fatal(q, e)
		}
	}
	call := func(method, path, auth, body, nonce string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/video"+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		if strings.HasPrefix(auth, "vb_") {
			r.Header.Set("Authorization", "Bearer "+auth)
		} else if auth != "" {
			r.AddCookie(&http.Cookie{Name: "video_bridge", Value: auth})
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://site.example")
		r.Header.Set("X-Video-Bridge", "1")
		r.Header.Set("Idempotency-Key", nonce)
		if strings.HasSuffix(path, "/content") {
			r.Header.Set("Range", "bytes=2-4")
		}
		h.ServeHTTP(w, r)
		return w
	}
	expect := func(code int, method, path, auth, body string) M {
		t.Helper()
		w := call(method, path, auth, body, "")
		if w.Code != code {
			t.Fatalf("%s %s 状态 %d，期望 %d", method, strings.Split(path, "?")[0], w.Code, code)
		}
		var out M
		json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	login := func(name string) string {
		w := call("GET", "/dashboard?token="+name, "", "", "")
		if w.Code != 303 || w.Header().Get("Location") != "/video/dashboard" {
			t.Fatal("登录错误")
		}
		return w.Result().Cookies()[0].Value
	}
	create := func(s string) string {
		return expect(200, "POST", "/api/keys", s, `{"name":"project"}`)["key"].(string)
	}
	manager, alice, bob := login("manager"), login("alice"), login("bob")
	ka, kb := create(alice), create(bob)
	var aliceKeyID int64
	if err := app.db.QueryRow(ctx, "SELECT id FROM keys WHERE digest=$1", digest(ka)).Scan(&aliceKeyID); err != nil {
		t.Fatal("无法读取测试 Key ID", err)
	}
	if w := call("GET", "/api/keys", alice, "", ""); w.Code != 200 || strings.Contains(w.Body.String(), ka) {
		t.Fatal("Key 列表泄露明文")
	}
	revealPath := fmt.Sprintf("/api/keys/%d/reveal", aliceKeyID)
	if got := expect(200, "POST", revealPath, alice, "{}")["key"]; got != ka {
		t.Fatal("首次查看 Key 错误")
	}
	if got := expect(200, "POST", revealPath, alice, "{}")["key"]; got != ka {
		t.Fatal("重复查看 Key 错误")
	}
	var encrypted string
	if err := app.db.QueryRow(ctx, "SELECT encrypted_secret FROM keys WHERE id=$1", aliceKeyID).Scan(&encrypted); err != nil || encrypted == "" || encrypted == ka {
		t.Fatal("Key 未按密文保存")
	}
	// 只有所属用户能读取完整 Key，管理员也不能借此读取用户凭据。
	expect(404, "POST", revealPath, bob, "{}")
	expect(404, "POST", revealPath, manager, "{}")
	expect(200, "POST", "/api/keys/"+fmt.Sprint(aliceKeyID), alice, `{"status":"disabled"}`)
	if got := expect(200, "POST", revealPath, alice, "{}")["key"]; got != ka {
		t.Fatal("停用 Key 后仍应允许所属用户复制")
	}
	expect(200, "POST", "/api/keys/"+fmt.Sprint(aliceKeyID), alice, `{"status":"active"}`)
	settings := func(enabled bool, art, admin string) string {
		get := expect(200, "GET", "/api/admin/settings", manager, "")
		data, _ := json.Marshal(M{"revision": get["revision"], "enabled": enabled, "rebate_safe": true, "purchase_multiplier": "1", "sale_multiplier": "1", "admin_key": admin, "artship_key": art})
		return string(data)
	}
	const config = "/api/admin/settings"
	const syncPath = "/api/admin/sync"
	first := settings(false, "original", "test")
	expect(200, "POST", config, manager, first)
	expect(409, "POST", config, manager, first)
	expect(200, "POST", syncPath, manager, "{}")
	// 原站流水不可读时不能开单，也不能用无效新密钥覆盖正在使用的密钥。
	historyOffline.Store(true)
	expect(502, "POST", config, manager, settings(true, "", ""))
	assertSQL("NOT enabled FROM settings")
	historyOffline.Store(false)
	expect(200, "POST", config, manager, settings(true, "", ""))
	expect(502, "POST", config, manager, settings(true, "", "unreadable"))
	assertSQL("enabled FROM settings")
	historyOffline.Store(true)
	expect(200, "POST", config, manager, settings(false, "", ""))
	historyOffline.Store(false)
	expect(200, "POST", config, manager, settings(true, "", ""))
	if adjustments.Load() != 0 {
		t.Fatal("接单前的兼容性检查不应触发调账")
	}
	if expect(200, "GET", config, manager, "")["sellable_count"] != float64(3) {
		t.Fatal("可售档位错误")
	}
	expect(403, "GET", config, alice, "")
	expect(200, "HEAD", "/api/keys", alice, `{"name":"unwanted"}`)
	expect(200, "HEAD", config, manager, settings(false, "", ""))
	assertSQL("(SELECT count(*)=2 FROM keys) AND (SELECT enabled FROM settings)")
	expect(400, "POST", videoPath, ka, `{}`)
	submit := func(body, nonce string, code int) string {
		t.Helper()
		path := videoPath
		if body == reference {
			path = arkPath
		}
		w := call("POST", path, ka, body, nonce)
		if w.Code != code {
			t.Fatalf("下单 %d，期望 %d", w.Code, code)
		}
		var result struct{ ID string }
		json.Unmarshal(w.Body.Bytes(), &result)
		return result.ID
	}
	a := submit(plain, "one", 200)
	if submit(plain, "one", 200) != a {
		t.Fatal("幂等失效")
	}
	submit(reference, "one", 409)
	assertSQL("balance=8 FROM site_users WHERE id=2")
	b := submit(reference, "two", 200)
	assertSQL("balance=5 FROM site_users WHERE id=2")
	if app.Drain(ctx) == nil {
		t.Fatal("未结订单允许卸载")
	}
	expect(409, "POST", config, manager, settings(false, "another", ""))
	work := func() {
		t.Helper()
		sql("UPDATE orders SET due=now() WHERE due IS NOT NULL")
		if ok, e := app.process(ctx); !ok || e != nil {
			t.Fatal("后台处理失败", ok, e)
		}
	}
	for range 3 {
		work()
	}
	assertSQL("balance=8 FROM site_users WHERE id=2")
	assertSQL("count(*)=3 AND sum(amount)=5+3 FROM events")
	if adjustments.Load() != 3 || provider.calls.Load() != 2 {
		t.Fatal("重复扣款或派单")
	}
	if expect(200, "GET", arkPath+"/"+a, ka, "")["status"] != "succeeded" {
		t.Fatal("方舟查单失败")
	}
	if expect(200, "GET", videoPath+"/"+b, ka, "")["status"] != "failed" {
		t.Fatal("查单失败")
	}
	media := videoPath + "/" + a + "/content"
	adminMedia := "/api/admin/orders/" + a + "/content"
	expect(403, "GET", "/api/admin/orders", alice, "")
	expect(403, "GET", adminMedia, alice, "")
	expect(403, "HEAD", adminMedia, bob, "")
	expect(401, "GET", adminMedia, "", "")
	expect(401, "GET", adminMedia, ka, "")
	expect(401, "GET", adminMedia, create(manager), "")
	// 混用会话和 Key 也不能让视频客户端意外获得管理员访问权。
	mixed := httptest.NewRequest("GET", "/video"+adminMedia, nil)
	mixed.AddCookie(&http.Cookie{Name: "video_bridge", Value: manager})
	mixed.Header.Set("Authorization", "Bearer "+kb)
	mixedResponse := httptest.NewRecorder()
	h.ServeHTTP(mixedResponse, mixed)
	if mixedResponse.Code != 403 {
		t.Fatal("管理取片不接受混合凭据")
	}
	expect(404, "GET", media, manager, "")
	expect(404, "GET", "/api/admin/orders/missing/content", manager, "")
	expect(409, "GET", "/api/admin/orders/"+b+"/content", manager, "")
	var upstream string
	if err := app.db.QueryRow(ctx, "SELECT upstream_id FROM orders WHERE id=$1", a).Scan(&upstream); err != nil || upstream == "" {
		t.Fatal("缺少上游任务号")
	}
	for _, field := range []string{"id=" + a, "task_id=" + a, "task_id=" + upstream} {
		data := expect(200, "GET", "/api/admin/orders?"+field, manager, "")
		if data["total"] != float64(1) {
			t.Fatal("管理员查单数量错误")
		}
		row := data["items"].([]any)[0].(map[string]any)
		if row["id"] != a || row["upstream_id"] != upstream {
			t.Fatal("本站与上游任务号对应错误")
		}
	}
	if expect(200, "GET", "/api/admin/orders?id="+upstream, manager, "")["total"] != float64(0) ||
		expect(200, "GET", "/api/orders?id="+upstream, alice, "")["total"] != float64(0) {
		t.Fatal("精确查单不应匹配渠道编号")
	}
	expect(404, "GET", "/api/admin/orders/"+upstream+"/content", manager, "")
	failed := expect(200, "GET", "/api/admin/orders?id="+b, manager, "")["items"].([]any)[0].(map[string]any)
	if !strings.HasPrefix(failed["upstream_id"].(string), "failed_") || failed["payment"] != "refunded" {
		t.Fatal("退款后仍应可查上游任务号")
	}
	userFailed := expect(200, "GET", "/api/orders?id="+b, alice, "")["items"].([]any)[0].(map[string]any)
	for _, row := range []map[string]any{failed, userFailed} {
		if row["error_code"] != "image_copyright" || row["error_type"] != "artship_video_error" || row["message"] != "Try different image." {
			t.Fatal("订单退款后丢失渠道错误")
		}
	}
	for _, path := range []string{videoPath, arkPath} {
		detail := expect(200, "GET", path+"/"+b, ka, "")["error"].(map[string]any)
		if detail["code"] != "image_copyright" || detail["type"] != "artship_video_error" || detail["message"] != "Try different image." {
			t.Fatal("查单丢失渠道错误")
		}
	}
	for _, p := range []string{videoPath + "/" + a, arkPath + "/" + a} {
		if strings.Contains(call("GET", p, ka, "", "").Body.String(), "upstream_") {
			t.Fatal("用户查单泄露上游信息")
		}
	}
	expect(409, "GET", videoPath+"/"+b+"/content", ka, "")
	expect(404, "GET", media, kb, "")
	expect(404, "GET", media, create(alice), "")
	expect(200, "POST", config, manager, settings(false, "another", ""))
	expect(200, "POST", syncPath, manager, "{}")
	expect(200, "POST", config, manager, settings(true, "", ""))
	w := call("GET", media, ka, "", "")
	if w.Code != 206 || w.Body.String() != "234" {
		t.Fatal("密钥轮换后的取片失败")
	}
	expect(206, "HEAD", media, alice, "")
	w = call("GET", adminMedia, manager, "", "")
	if w.Code != 206 || w.Body.String() != "234" || w.Header().Get("Content-Range") != "bytes 2-4/10" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("管理员跨用户分段取片失败")
	}
	w = call("HEAD", adminMedia, manager, "", "")
	if w.Code != 206 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "3" {
		t.Fatal("管理员取片响应头错误")
	}
	assertSQL("count(*)=2 FROM audit WHERE actor=1 AND action='order.content' AND detail=(SELECT id FROM orders WHERE nonce='one')")
	assertSQL("balance=8 FROM site_users WHERE id=2")
	if adjustments.Load() != 3 || provider.calls.Load() != 2 {
		t.Fatal("取片不应调账或派单")
	}
	expect(200, "GET", "/api/admin/summary", manager, "")
	for _, p := range []string{"/api/orders", "/api/prices", "/api/keys"} {
		w = call("GET", p, alice, "", "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "upstream_") || strings.Contains(w.Body.String(), ka) || strings.Contains(w.Body.String(), "original") {
			t.Fatal("面板信息错误")
		}
	}
	// 多笔不同订单竞争同一余额，只有一次原站扣款。
	results := make(chan int, 8)
	for i := range 8 {
		go func() { results <- call("POST", videoPath, kb, plain, fmt.Sprint(i)).Code }()
	}
	counts := map[int]int{}
	for range 8 {
		counts[<-results]++
	}
	if counts[200] != 1 || counts[402] != 7 || adjustments.Load() != 4 {
		t.Fatal(counts)
	}
	work()
	// 同步或设置变更后，旧表单不能覆盖最新定价。按条价格不乘时长。
	const price = "/api/admin/prices"
	change := func(fixed string) string {
		revision := expect(200, "GET", price, manager, "")["revision"]
		data, _ := json.Marshal(M{"revision": revision, "model": "seedance-2.5-eco", "resolution": "720p", "enabled": true, "fixed_price": fixed, "model_multiplier": "2"})
		return string(data)
	}
	eco := strings.Replace(plain, "2.5", "2.5-eco", 1)
	old := change("0.1")
	expect(200, "POST", price, manager, old)
	expect(409, "POST", price, manager, old)
	submit(eco, "cheap", 400)
	expect(200, "POST", price, manager, change(""))
	submit(eco, "eco", 200)
	assertSQL("balance=7 FROM site_users WHERE id=2")
	sql("UPDATE settings SET last_sync=now()-interval '25 hours'")
	submit(plain, "expired", 503)
	work()
	expect(200, "POST", syncPath, manager, "{}")
	// 原站已记账而 HTTP 应答失败。扣款只能查账后退款，退款确认也不能第二次加款。
	n := adjustments.Load()
	lost.Store(true)
	submit(plain, "lostdebit", 503)
	assertSQL("payment='refunding' FROM orders WHERE nonce='lostdebit'")
	work()
	lost.Store(false)
	assertSQL("payment='refunded' FROM orders WHERE nonce='lostdebit'")
	if adjustments.Load() != n+2 {
		t.Fatal("发生自动重放")
	}
	offline.Store(true)
	submit(plain, "unresolved", 503)
	expect(200, "POST", config, manager, settings(true, "", "new"))
	review := func() (string, string) {
		data := expect(200, "GET", "/api/admin/orders?review=1", manager, "")
		rows := data["items"].([]any)
		if len(rows) != 1 {
			t.Fatal("待核对订单数量错误")
		}
		row := rows[0].(M)
		v, _ := json.Marshal(M{"payment": row["payment"], "review_version": row["review_version"], "action": "confirm", "reason": "测试已核实"})
		return "/api/admin/orders/" + row["id"].(string) + "/reconcile", string(v)
	}
	endpoint, debit := review()
	// 模拟从其他凭证核实原站已扣。
	sql("UPDATE site_users SET balance=balance-2 WHERE id=2")
	expect(200, "POST", endpoint, manager, debit)
	work()
	expect(409, "POST", endpoint, manager, debit)
	_, refund := review()
	offline.Store(false)
	expect(200, "POST", endpoint, manager, strings.Replace(refund, "confirm", "not_applied", 1))
	work()
	assertSQL("balance=7 FROM site_users WHERE id=2")
	assertSQL("payment='refunded' AND message='提交中断' FROM orders WHERE nonce='unresolved'")
	for _, reason := range []string{"refuse", "lost"} {
		submit(strings.Replace(plain, "lake", reason, 1), reason, 502)
		work()
	}
	assertSQL("NOT risk FROM orders WHERE nonce='refuse'")
	replayed := call("POST", videoPath, ka, strings.Replace(plain, "lake", "refuse", 1), "refuse")
	var refusal struct {
		Error struct{ Code, Type, Message string }
	}
	if replayed.Code != 502 || json.Unmarshal(replayed.Body.Bytes(), &refusal) != nil || refusal.Error.Code != "bad_input" || refusal.Error.Type != "invalid_request" || refusal.Error.Message != "Unsupported file format" {
		t.Fatal("拒单退款后幂等请求没有返回原始渠道错误")
	}
	assertSQL("count(*)=1 FROM orders WHERE nonce='refuse' AND payment='refunded' AND message='Unsupported file format'")
	assertSQL("risk FROM orders WHERE nonce='lost'")
	// 重启后从已落库的扣款意图、未保存受理号、已领取退款等状态恢复。
	restart := func() { app.Close(); app = open(); h = app.Handler() }
	submit(plain, "crash", 200)
	sql("UPDATE orders SET status='submitting',upstream_id='' WHERE nonce='crash'")
	calls := provider.calls.Load()
	restart()
	work()
	restart()
	work()
	// 模拟原站已入账、外挂还未确认就退出。下次启动只能核查流水。
	for _, op := range []string{"subtract", "add"} {
		submit(plain, "crash-"+op, 200)
		if op == "subtract" {
			sql("UPDATE orders SET payment='pending',status='submitting',upstream_id='' WHERE nonce='crash-subtract'")
			sql("UPDATE events SET status='pending' WHERE order_id=(SELECT id FROM orders WHERE nonce='crash-subtract')")
		} else {
			sql("UPDATE orders SET status='submitting',upstream_id='' WHERE nonce='crash-add'")
			work()
			sql("UPDATE events SET status='review' WHERE operation='add' AND order_id=(SELECT id FROM orders WHERE nonce='crash-add')")
			sql("INSERT INTO history SELECT ref,amount FROM events WHERE operation='add' AND order_id=(SELECT id FROM orders WHERE nonce='crash-add')")
			sql("UPDATE site_users SET balance=balance+2 WHERE id=2")
		}
		n := adjustments.Load()
		restart()
		work()
		if adjustments.Load() != n {
			t.Fatal("重启重放原站已执行的操作")
		}
		if op == "subtract" {
			work()
		}
		assertSQL("balance=7 FROM site_users WHERE id=2")
	}
	calls += 2
	if provider.calls.Load() != calls {
		t.Fatal("重启重复派单")
	}
	assertSQL("balance=7 FROM site_users WHERE id=2")
	submit(plain, "timeout", 200)
	sql("UPDATE orders SET created_at=now()-interval '25 hours' WHERE nonce='timeout'")
	var before job
	if e := app.db.QueryRow(ctx, "SELECT id FROM orders WHERE nonce='timeout'").Scan(&before.id); e != nil {
		t.Fatal(e)
	}
	before, _ = get(ctx, app.db, before.id, "")
	work()
	work()
	if e := app.saveResult(ctx, before, contract.Result{ID: before.upstream, Status: "completed", URL: "private"}, false); !errors.Is(e, stale) {
		t.Fatal("晚到的成功覆盖了退款")
	}
	submit(plain, "poll", 200)
	sql("UPDATE orders SET failures=18,upstream_id='unknown' WHERE nonce='poll'")
	work()
	assertSQL("failures=19 AND status='queued' FROM orders WHERE nonce='poll'")
	work()
	work()
	assertSQL("payment='refunded' AND risk FROM orders WHERE nonce='poll'")
	alice = login("alice")
	manager = login("manager")
	sql("UPDATE site_users SET role='user' WHERE id=1")
	expect(403, "GET", adminMedia, manager, "")
	expect(403, "GET", "/api/admin/orders?task_id="+upstream, manager, "")
	expect(403, "GET", config, manager, "")
	sql("UPDATE site_users SET status='disabled' WHERE id=2")
	expect(403, "GET", media, ka, "")
	expect(403, "GET", "/api/me", alice, "")
	sql("UPDATE site_users SET status='active',deleted_at=now() WHERE id=2")
	expect(403, "GET", media, ka, "")
	sql("UPDATE site_users SET deleted_at=NULL WHERE id=2")
	submit(reference, "revoked", 200)
	expect(200, "POST", "/api/keys/1", alice, `{"status":"revoked"}`)
	expect(409, "POST", revealPath, alice, "{}")
	expect(401, "GET", media, ka, "")
	expect(206, "GET", media, alice, "")
	work()
	work()
	assertSQL("balance=7 FROM site_users WHERE id=2")
	expect(303, "GET", "/dashboard?token=bad", alice, "")
	expect(401, "GET", "/api/me", alice, "")
	alice = login("alice")
	expect(200, "POST", "/api/logout", alice, "{}")
	expect(401, "GET", "/api/me", alice, "")
	if app.Drain(ctx) != nil {
		t.Fatal("已结订单不能排空")
	}
}
