package artship

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"sub2api-video-bridge/internal/contract"
)

func TestTaskFailureDetails(t *testing.T) {
	for _, tc := range []struct{ raw, code, kind, message string }{
		{`{"code":"image_copyright","type":"artship_video_error","message":"The image may contain copyrighted material. Try different image."}`, "image_copyright", "artship_video_error", "The image may contain copyrighted material. Try different image."},
		{`{"code":"Future.Error-123","message":"请更换图片\nRequest ID: trace-123"}`, "Future.Error-123", "", "请更换图片\nRequest ID: trace-123"},
		{`{"code":429,"message":"Too many requests"}`, "429", "", "Too many requests"},
		{`{"code":"content_policy"}`, "content_policy", "", "内容审核未通过"},
		{`"invalid reference"`, "task_failed", "", "invalid reference"},
		{`{"message":"请重试\u0000"}`, "task_failed", "", "请重试"},
		{`null`, "task_failed", "", "视频生成失败，请检查输入或联系站长"},
	} {
		p := fixtureProvider(func(r *http.Request) *http.Response {
			return reply(200, `{"id":"task_check","status":"failed","error":`+tc.raw+`}`)
		})
		got, err := p.Poll(t.Context(), "channel-key", "task_check")
		if err != nil || got.Code != tc.code || got.ErrorType != tc.kind || got.Message != tc.message {
			t.Errorf("解析错误字段失败 %+v %v", got, err)
		}
	}
}

func TestStructuredCreateErrors(t *testing.T) {
	for _, tc := range []struct {
		status   int
		raw      string
		rejected bool
	}{
		{422, `{"error":{"code":"InvalidImage","type":"invalid_request","message":"素材尺寸不符","debug":"private"}}`, true},
		{400, `{"error":{"code":"InvalidImage","type":"invalid_request"},"message":"素材尺寸不符"}`, true},
		{503, `{"code":"InvalidImage","type":"invalid_request","message":"素材尺寸不符"}`, false},
		{200, `{"error":{"code":"InvalidImage","type":"invalid_request","message":"素材尺寸不符"}}`, false},
	} {
		p := fixtureProvider(func(r *http.Request) *http.Response { return reply(tc.status, tc.raw) })
		req, err := p.Normalize([]byte(`{"model":"seedance-2.5","prompt":"sea"}`), false)
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.Submit(t.Context(), "channel-key", req)
		var detail *contract.TaskError
		if !errors.As(err, &detail) || errors.Is(err, contract.ErrRejected) != tc.rejected || detail.Code != "InvalidImage" || detail.Type != "invalid_request" || detail.Message != "素材尺寸不符" || strings.Contains(err.Error(), "素材") {
			t.Fatalf("HTTP %d 任务错误分类或字段异常", tc.status)
		}
	}
	for _, raw := range []string{"<html>private</html>", `{"debug":"private"}`, `{"message":"` + strings.Repeat("x", 65536) + `"}`} {
		p := fixtureProvider(func(r *http.Request) *http.Response { return reply(502, raw) })
		_, err := p.Poll(t.Context(), "channel-key", "task_check")
		var detail *contract.TaskError
		if err == nil || errors.As(err, &detail) {
			t.Fatal("异常正文不应返回给用户")
		}
	}
}

func TestPublicErrorRedaction(t *testing.T) {
	msg := publicText("图片无效 my-channel Bearer token123 https://source.example/a?sig=private sk-0123456789 token=xyz task_1234567890123456789012345，编号 req-123", "my-channel")
	for _, s := range []string{"my-channel", "token123", "source.example", "private", "0123456789", "xyz", "task_"} {
		if strings.Contains(msg, s) {
			t.Error("错误文本包含敏感信息")
		}
	}
	if !strings.Contains(msg, "图片无效") || !strings.Contains(msg, "req-123") || len([]rune(publicText(strings.Repeat("字", 5000), "test"))) != 4097 {
		t.Fatal("未正确保留正常信息或限制文本长度")
	}
}
