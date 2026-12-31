package artship

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"sub2api-video-bridge/internal/contract"
)

// 内存 HTTP 传输只存在于测试构建中，保留实际 URL 以检查每一跳的认证边界。
type fixture func(*http.Request) *http.Response

func (f fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	res := f(r)
	res.Request = r
	return res, nil
}
func fixtureProvider(fn fixture) *provider {
	p := New().(*provider)
	p.apiClient.Transport = fn
	p.mediaClient.Transport = fn
	return p
}

func reply(status int, body string) *http.Response {
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.WriteString(body)
	return w.Result()
}

const suffix = `tier("unsupported_resolution", u("seconds") * 0)`
const reference = `u("resolution") == "1080p" && u("with_reference_video") != true ? tier("1080p", u("seconds") * 0.85) : u("resolution") == "1080p" && u("with_reference_video") == true ? tier("1080p_ref", u("seconds") * 1.700) : ` + suffix
const flat = `u("resolution") == "720p" ? tier("720p", 1.5) : ` + suffix

func TestPricingAndModelIntersection(t *testing.T) {
	prices := []pricingRow{
		{Model: "seedance-2.5", pricingRule: pricingRule{Mode: "tiered_expr", Expr: flat}, Variants: []pricingRule{{Plugin: "seedance-relay", Mode: "tiered_expr", Expr: reference}}},
		{Model: "muse-video-2.0", pricingRule: pricingRule{Mode: "tiered_expr", Expr: flat}},
		{Model: "model-other", pricingRule: pricingRule{Mode: "tiered_expr", Expr: flat}},
		{Model: "kling4.5", pricingRule: pricingRule{Mode: "tiered_expr", Expr: flat}},
		{Model: "seedance-2.5-eco", pricingRule: pricingRule{Mode: "tiered_expr", Expr: flat}, Variants: []pricingRule{{Plugin: "another", Mode: "tiered_expr", Expr: reference}}},
	}
	p := fixtureProvider(func(r *http.Request) *http.Response {
		if r.Method != "GET" {
			t.Fatal("错误的方法")
		}
		switch r.URL.String() {
		case origin + "/v1/models":
			if r.Header.Get("Authorization") != "Bearer test" {
				t.Fatal("未传递模型查询凭据")
			}
			return reply(200, `{"data":[{"id":"seedance-2.5"},{"id":"muse-video-2.0"},{"id":"model-other"},{"id":"seedance-2.5-eco"}]}`)
		case origin + "/api/pricing":
			if r.Header.Get("Authorization") != "" {
				t.Fatal("公开价表不应收到凭据")
			}
			data, _ := json.Marshal(object{"success": true, "data": prices})
			return reply(200, string(data))
		}
		t.Fatal("未知请求")
		return nil
	})
	got, e := p.Catalog(t.Context(), "test")
	if e != nil || len(got) != 4 {
		t.Fatalf("价表选择错误 %+v %v", got, e)
	}
	if got[0].Unit != "task" || got[0].Price != "1.5" || got[0].Reference || !got[1].Reference ||
		got[2].Unit != "second" || got[2].Price != "0.85" || got[2].Reference || !got[3].Reference || got[3].Price != "1.700" {
		t.Fatalf("计价错误 %+v", got)
	}
	prices = append(prices, prices[0])
	if _, err := p.Catalog(t.Context(), "test"); err == nil {
		t.Fatal("重复模型不应通过")
	}
}

func TestUnsupportedRules(t *testing.T) {
	for _, expr := range []string{flat + "extra", strings.Replace(flat, "1.5", "0", 1), strings.Replace(flat, "1.5", "other()", 1), strings.Replace(flat, suffix, flat, 1), strings.Replace(flat, suffix, "1", 1)} {
		if got := tiers(pricingRow{Model: "seedance-2.5", pricingRule: pricingRule{Mode: "tiered_expr", Expr: expr}}); len(got) != 0 {
			t.Fatalf("不应启用无效档位 %+v", got)
		}
	}
}
func TestTaskLifecycle(t *testing.T) {
	var submitted []byte
	var status string
	count := 0
	p := fixtureProvider(func(r *http.Request) *http.Response {
		if r.Header.Get("Authorization") != "Bearer test" {
			t.Fatal("鉴权字段错误")
		}
		if r.Method == "POST" && r.URL.String() == origin+"/v1/videos" {
			count++
			submitted, _ = io.ReadAll(r.Body)
			return reply(200, `{"id":"task_public","status":"queued"}`)
		}
		if r.Method == "GET" && r.URL.String() == origin+"/v1/videos/task_public" {
			return reply(200, status)
		}
		t.Fatal("未知请求")
		return nil
	})
	req, err := p.Normalize([]byte(`{"model":"seedance-2.5","prompt":"海","duration":7}`), false)
	if err != nil {
		t.Fatal(err)
	}
	r, err := p.Submit(t.Context(), "test", req)
	if err != nil || r.Status != "queued" || !bytes.Equal(req.Body, submitted) {
		t.Fatal("提交与计费参数不一致", err)
	}
	req.Seconds = 8
	if _, err := p.Submit(t.Context(), "test", req); err == nil || count != 1 {
		t.Fatal("计价与创建数据不符时禁止发送")
	}
	for _, body := range []string{
		`{"id":"task_public","status":"unknown"}`,
		`{"id":"task_wrong","status":"completed","video_url":"https://cdn.artship.top/v.mp4"}`,
		`{"id":"task_public","status":"completed","video_url":"/v1/videos/task_wrong/content"}`,
	} {
		status = body
		if _, err = p.Poll(t.Context(), "test", r.ID); err == nil {
			t.Fatal("任务状态无效时不能结算")
		}
	}
	status = `{"id":"task_public","status":"failed","error":{"code":"content_policy","message":"sensitive"}}`
	if x, e := p.Poll(t.Context(), "test", r.ID); e != nil || x.Code != "content_policy" || x.Message != "sensitive" {
		t.Fatal("已有本地文案也必须优先显示渠道说明")
	}
	status = `{"id":"task_public","status":"completed","video_url":"https://external.example/v.mp4"}`
	if x, e := p.Poll(t.Context(), "test", r.ID); e != nil || x.URL != "/v1/videos/task_public/content" || x.Progress != 100 {
		t.Fatal("外域直链应交给认证接口代理")
	}
	status = `{"id":"task_public","status":"completed","video_url":"https://cdn.artship.top/v.mp4"}`
	if x, e := p.Poll(t.Context(), "test", r.ID); e != nil || x.URL != "https://cdn.artship.top/v.mp4" {
		t.Fatal("官方 CDN 地址未正确保留")
	}
}
func TestMediaBoundaries(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "::ffff:127.0.0.1", "10.0.0.1", "198.18.0.1", "100.64.0.1", "169.254.169.254", "fc00::1", "2001:db8::1"} {
		if publicIP(netip.MustParseAddr(s)) {
			t.Error("不能访问非公开地址", s)
		}
	}
	for _, s := range []string{"http://cdn.artship.top/a", "https://cdn.artship.top.example/a", "https://user@cdn.artship.top/a", "https://cdn.artship.top:8443/a", "//cdn.artship.top/a"} {
		if validCDN(s) {
			t.Error("域名未正确限制", s)
		}
	}
	if !validPartial("bytes 2-4/5", "bytes=-3", 3) || validPartial("bytes 2-4/5", "bytes=2-3", 3) || validPartial("bytes 2-4/5", "bytes=2-", 9) {
		t.Error("分段校验错误")
	}
}

func TestMedia(t *testing.T) {
	const content = "/v1/videos/task_1/content"
	const cdn = "https://cdn.artship.top/asset.mp4"
	target := cdn
	hits := 0
	p := fixtureProvider(func(r *http.Request) *http.Response {
		hits++
		w := httptest.NewRecorder()
		if r.URL.String() == origin+content {
			if r.Header.Get("Authorization") != "Bearer test" {
				t.Fatal("鉴权失败")
			}
			w.Header().Set("Location", target)
			w.WriteHeader(307)
			return w.Result()
		}
		if r.URL.String() != cdn || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
			t.Fatal("非法地址或携带凭据")
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Set-Cookie", "private")
		if r.Method == "HEAD" {
			w.Header().Set("Content-Length", "7")
			w.WriteHeader(200)
			return w.Result()
		}
		switch r.Header.Get("Range") {
		case "bytes=1-3":
			w.Header().Set("Content-Range", "bytes 1-3/7")
			w.WriteHeader(206)
			w.WriteString("bcd")
		case "bytes=20-":
			w.Header().Set("Content-Range", "bytes */7")
			w.WriteHeader(416)
			w.WriteString("internal")
		default:
			w.WriteString("abcdefg")
		}
		return w.Result()
	})
	for _, x := range []struct {
		method, rng string
		code        int
		body        string
	}{
		{"GET", "bytes=1-3", 206, "bcd"}, {"GET", "bytes=20-", 416, ""}, {"HEAD", "", 200, ""}, {"GET", "bytes=0-", 200, "abcdefg"}, {"GET", "bytes=1-3,4-5", 416, ""},
	} {
		res, e := p.Media(t.Context(), "test", "task_1", content, x.method, x.rng)
		if e != nil {
			t.Fatal(e)
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != x.code || res.Header.Get("Set-Cookie") != "" || res.Header.Get("Location") != "" || string(b) != x.body || err != nil {
			t.Fatal("取片结果不符合约定", x)
		}
	}
	target = "https://external.example/a"
	if _, e := p.Media(t.Context(), "test", "task_1", content, "GET", ""); e == nil || hits != 9 {
		t.Fatal("不应跟随非受信跳转")
	}
	if _, e := p.Media(t.Context(), "test", "task_2", content, "GET", ""); e == nil || hits != 9 {
		t.Fatal("任务 ID 必须匹配")
	}
}

func TestNoReplayOrRedirectOnCreateFailure(t *testing.T) {
	for status, rejected := range map[int]bool{
		200: false, 202: false, 307: false, 400: true, 401: true, 402: true, 403: true,
		404: true, 405: true, 408: false, 409: false, 413: true, 415: true, 422: true,
		429: true, 500: false, 502: false, 504: false,
	} {
		hits := 0
		p := fixtureProvider(func(r *http.Request) *http.Response {
			hits++
			res := reply(status, `{"error":{"code":"private","message":"private"}}`)
			res.Header.Set("Location", "https://other.example/private")
			return res
		})
		body, err := p.Normalize([]byte(`{"model":"seedance-2.5","prompt":"test"}`), false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Submit(t.Context(), "test", body)
		if err == nil || strings.Contains(err.Error(), "private") || hits != 1 {
			t.Fatal("不应重试或返回原始错误")
		}
		if errors.Is(err, contract.ErrRejected) != rejected {
			t.Errorf("HTTP %d 错误分类不符，得到 %v", status, err)
		}
		if _, err := p.Poll(t.Context(), "test", "task_query"); errors.Is(err, contract.ErrRejected) {
			t.Errorf("查询响应不能判定为创建拒绝，HTTP %d", status)
		}
	}
}

func TestStreamLimitsAndErrors(t *testing.T) {
	for _, tc := range []struct {
		status    int
		kind, rng string
		length    int64
		valid     bool
	}{
		{200, "text/html", "", 6, false},
		{200, "video/mp4", "", maxMedia + 1, false},
		{206, "video/mp4", "bytes 0-2/7", 2, false},
		{206, "video/mp4", "bytes 0-2/7", 3, true},
		{404, "application/json", "", 7, true},
		{410, "application/json", "", 7, true},
		{500, "application/json", "", 7, false},
	} {
		resp := reply(tc.status, "xyz")
		resp.ContentLength = tc.length
		resp.Header.Set("Content-Type", tc.kind)
		resp.Header.Set("Content-Range", tc.rng)
		res, err := cleanResponse(resp, "bytes=0-2")
		if tc.valid != (err == nil) {
			t.Errorf("媒体响应判定错误 %+v", tc)
		}
		if err == nil {
			b, e := io.ReadAll(res.Body)
			res.Body.Close()
			if e != nil || tc.status >= 400 && len(b) != 0 {
				t.Error("下载错误不能携带上游响应正文")
			}
		}
	}
	b := &boundedBody{ReadCloser: io.NopCloser(strings.NewReader("abcdef")), remaining: 3}
	if out, err := io.ReadAll(b); err == nil || string(out) != "abc" {
		t.Error("未知长度响应没有在上限中止")
	}
}

func TestInterruptedHTTP(t *testing.T) {
	// 响应中断前已返回合法 JSON 前缀时，也不能把未读完的响应视为有效受理回执。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "125")
		_, _ = io.WriteString(w, `{"id":"task_abc","status":"queued"}`)
	}))
	defer server.Close()
	c := server.Client()
	p := New().(*provider)
	p.apiClient.Transport = roundTripper(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme = "http"
		r.URL.Host = strings.TrimPrefix(server.URL, "http://")
		return c.Transport.RoundTrip(r)
	})
	_, err := p.Poll(t.Context(), "test", "task_abc")
	if err == nil {
		t.Fatal("未完整读取的 HTTP 响应应返回错误")
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (rt roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func TestRangeBoundsAndTruncation(t *testing.T) {
	for _, bad := range []string{"bytes=-0", "bytes=7-2", "bytes=-", "bytes=0-,3-"} {
		if validRange(bad) {
			t.Errorf("不能接受 %s", bad)
		}
	}
	for _, valid := range []string{"bytes=0-0", "bytes=2-", "bytes=-2"} {
		if !validRange(valid) {
			t.Errorf("应接受 %s", valid)
		}
	}
	res := reply(206, "xy")
	res.Header.Set("Content-Type", "video/mp4")
	res.Header.Set("Content-Range", "bytes 2-4/5")
	res.ContentLength = -1
	out, err := cleanResponse(res, "bytes=2-4")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Body.Close()
	if _, err = io.ReadAll(out.Body); err != io.ErrUnexpectedEOF {
		t.Fatal("不得将截断的分段响应判为完整")
	}
}

func TestCatalogOnlyPurchasableTiers(t *testing.T) {
	for _, tc := range []struct {
		model, duration string
		reference       bool
	}{
		{"omni-flash-1.2", "3–15 秒", false},
		{"kling4.5", "4–45 秒", false},
		{"happywan", "4–45 秒", true},
		{"seedance-2.5", "4–30 秒", true},
		{"seedance-2.0-mini", "4–15 秒", true},
		{"muse-video-2.0", "4–30 秒", true},
		{"MiniMax-H3", "正整数秒，普通生成默认 5 秒，范围以渠道为准", true},
	} {
		for _, extra := range []string{"", "-eco"} {
			for _, resolution := range resolutions {
				row := pricingRow{Model: tc.model + extra, pricingRule: pricingRule{Mode: "tiered_expr", Expr: strings.ReplaceAll(flat, "720p", resolution)}}
				got := tiers(row)
				want := 1
				if tc.reference {
					want++
				}
				if (tc.model == "omni-flash-1.2" && resolution == "480p") || (tc.model == "muse-video-2.0" && resolution != "720p") {
					want = 0
				}
				if len(got) != want {
					t.Errorf("%s %s 需要 %d 条可售档位，实际 %+v", row.Model, resolution, want, got)
				}
				for i, tier := range got {
					if tier.Duration != tc.duration || tier.Reference != (i == 1) || tier.Resolution != resolution {
						t.Errorf("档位信息错误 %+v", tier)
					}
				}
			}
		}
	}
	got := tiers(pricingRow{Model: "omni-flash-1.2", pricingRule: pricingRule{Mode: "tiered_expr", Expr: reference}})
	if len(got) != 1 || got[0].Reference || got[0].Price != "0.85" {
		t.Errorf("显式参考视频价也不能使 Omni 接受视频，实际 %+v", got)
	}
}

type lostResponse struct{ requests int }

func (l *lostResponse) RoundTrip(r *http.Request) (*http.Response, error) {
	l.requests++
	defer r.Body.Close()
	_, _ = io.Copy(io.Discard, r.Body)
	return nil, io.ErrUnexpectedEOF
}

func TestSubmitLostResponse(t *testing.T) {
	p := New().(*provider)
	transport := new(lostResponse)
	p.apiClient.Transport = transport
	req, err := p.Normalize([]byte(`{"model":"seedance-2.5","prompt":"test"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Submit(t.Context(), "", req); !errors.Is(err, contract.ErrRejected) || transport.requests != 0 {
		t.Error("发出前拒绝应排除采购成本")
	}
	if _, err := p.Submit(t.Context(), "test", req); err == nil || errors.Is(err, contract.ErrRejected) || transport.requests != 1 {
		t.Error("提交后断连时不能重发或判定为明确拒绝")
	}
}
