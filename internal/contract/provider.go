package contract

import (
	"context"
	"errors"
	"net/http"
)

type Tier struct {
	Duration   string `json:"duration"`
	Model      string `json:"model"`
	Resolution string `json:"resolution"`
	Reference  bool   `json:"reference"`
	Unit       string `json:"unit"`  // second 或 task
	Price      string `json:"price"` // 十进制基准价
}
type Request struct {
	Model, Resolution, Ratio string
	Reference                bool
	Seconds                  int
	Body                     []byte
}
type Result struct {
	ID, Status, URL, Code, ErrorType, Message string
	Progress                                  int
} // queued,in_progress,completed,failed
// Provider 仅持有渠道凭据。Body 是生成指令的规范形式，也是客户端幂等校验的依据。
// 只有明确拒绝创建时 Submit 才可返回 ErrRejected，其他错误均按未知成本处理。
type Provider interface {
	Catalog(ctx context.Context, key string) ([]Tier, error)
	Normalize(raw []byte, ark bool) (Request, error)
	Submit(ctx context.Context, key string, req Request) (Result, error)
	Poll(ctx context.Context, key, id string) (Result, error)
	Media(ctx context.Context, key, id, link, method, byteRange string) (*http.Response, error)
}

var ErrRejected = errors.New("供应商明确拒绝创建")

// TaskError 只携带适配器筛选后的公开字段。日志和拒单分类仍使用原有的错误原因。
type TaskError struct {
	Code, Type, Message string
	Cause               error
}

func (e *TaskError) Error() string { return e.Cause.Error() }
func (e *TaskError) Unwrap() error { return e.Cause }
