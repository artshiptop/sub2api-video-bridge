package artship

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

	"sub2api-video-bridge/internal/contract"
)

// 只读取协议中的公开错误字段。额外的调试数据、请求体和媒体地址不能随错误返回。
type errorBody struct {
	Error   json.RawMessage `json:"error"`
	Code    json.RawMessage `json:"code"`
	Type    string          `json:"type"`
	Message string          `json:"message"`
}

var (
	errorLabel    = regexp.MustCompile(`^[a-zA-Z0-9_.:/-]{1,128}$`)
	sensitiveText = regexp.MustCompile(`(?i)https?://[^\s<>"'，。；]+|\bbearer\s+[^\s,;"']+|\b(?:sk-|vb_)[a-z0-9_=-]{6,}|\btask_[a-z0-9_-]{20,}|\b(?:api[_-]?key|token|password|signature|secret)\s*["']?\s*[:=]\s*["']?[^\s,;"']+`)
)

func publicText(s, key string) string {
	// 先脱敏再截断，避免在截断处留下半个密钥。PostgreSQL 的 text 不接受 NUL。
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
	if key != "" {
		s = strings.ReplaceAll(s, key, "[已隐藏]")
	}
	s = sensitiveText.ReplaceAllString(s, "[已隐藏]")
	runes := []rune(strings.TrimSpace(s))
	if len(runes) > 4096 {
		return string(runes[:4096]) + "…"
	}
	return string(runes)
}

func (b errorBody) details(key string) (string, string, string) {
	var nested errorBody
	var text string
	if json.Unmarshal(b.Error, &nested) == nil {
		if nested.Message != "" {
			b.Message = nested.Message
		}
		if len(nested.Code) > 0 && string(nested.Code) != "null" {
			b.Code = nested.Code
		}
		if nested.Type != "" {
			b.Type = nested.Type
		}
	} else if json.Unmarshal(b.Error, &text) == nil && text != "" {
		b.Message = text
	}
	// 兼容字符串和数字错误码，禁止把数组或对象的 JSON 直接放进前端。
	var code string
	if json.Unmarshal(b.Code, &code) != nil {
		var n json.Number
		if json.Unmarshal(b.Code, &n) == nil {
			code = n.String()
		}
	}
	cleanLabel := func(s string) string {
		if !errorLabel.MatchString(s) || publicText(s, key) != s {
			return ""
		}
		return s
	}
	return cleanLabel(code), cleanLabel(b.Type), publicText(b.Message, key)
}

func (b errorBody) withCause(key string, cause error) error {
	code, kind, message := b.details(key)
	if code == "" && kind == "" && message == "" {
		return cause
	}
	return &contract.TaskError{Code: code, Type: kind, Message: message, Cause: cause}
}
