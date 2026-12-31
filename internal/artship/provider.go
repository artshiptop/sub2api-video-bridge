package artship

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"sub2api-video-bridge/internal/contract"
)

const origin = "https://artship.top"
const maxJSON = 8 << 20

var taskID = regexp.MustCompile(`^task_[a-zA-Z0-9_-]{1,192}$`)

type provider struct {
	apiClient, mediaClient *http.Client
}

func New() contract.Provider {
	// 不让标准库为授权请求自动追随跳转。文件下载每一跳都重新构造请求并单独审查目标。
	noRedirect := func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	transport := &http.Transport{
		DialContext: dialPublic, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 75 * time.Second,
		DisableCompression: true, IdleConnTimeout: 60 * time.Second, MaxIdleConnsPerHost: 16,
	}
	return &provider{
		apiClient:   &http.Client{Transport: transport, CheckRedirect: noRedirect, Timeout: 90 * time.Second},
		mediaClient: &http.Client{Transport: transport, CheckRedirect: noRedirect, Timeout: 10 * time.Minute},
	}
}

// 不在返回的错误中包含响应原文、请求 URL、认证信息或上游标识。
func (p *provider) api(ctx context.Context, key, path string, body []byte, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, origin+path, bytes.NewReader(body))
	if err != nil {
		return errors.New("无法构造视频请求")
	}
	if path != "/api/pricing" {
		if strings.TrimSpace(key) == "" {
			return errors.New("未设置渠道凭据")
		}
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	res, err := p.apiClient.Do(req)
	if err != nil {
		return errors.New("视频服务连接异常")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var cause error = fmt.Errorf("视频服务请求失败 (HTTP %d)", res.StatusCode)
		// 创建失败均退款。仅明确拒单可排除采购成本，超时、冲突等结果未知的订单仍计入成本。
		if method == http.MethodPost && path == "/v1/videos" {
			switch res.StatusCode {
			case http.StatusBadRequest, http.StatusUnauthorized, http.StatusPaymentRequired,
				http.StatusForbidden, http.StatusNotFound, http.StatusMethodNotAllowed,
				http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType,
				http.StatusUnprocessableEntity, http.StatusTooManyRequests:
				cause = fmt.Errorf("%w (HTTP %d)", contract.ErrRejected, res.StatusCode)
			}
		}
		// 只解析任务接口的结构化错误。网页、代理异常和其他接口的响应体不外发。
		if res.StatusCode >= 400 && (path == "/v1/videos" || strings.HasPrefix(path, "/v1/videos/")) {
			const limit = 64 << 10
			data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
			var body errorBody
			if err == nil && len(data) <= limit && json.Unmarshal(data, &body) == nil {
				return body.withCause(key, cause)
			}
		}
		return cause
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxJSON+1))
	if err != nil || len(data) > maxJSON || json.Unmarshal(data, out) != nil {
		return errors.New("视频服务响应异常")
	}
	return nil
}

type snapshot struct {
	ID       string  `json:"id"`
	TaskID   string  `json:"task_id"`
	Status   string  `json:"status"`
	URL      string  `json:"video_url"`
	Progress float64 `json:"progress"`
	errorBody
}

var failureText = map[string]string{
	"task_failed":              "视频生成失败，请检查输入或联系站长",
	"terminated_by_admin":      "任务已终止",
	"media_publish_failed":     "成片处理失败",
	"invalid_image_size":       "输入图片尺寸无效",
	"audio_copyright":          "请更换可能受版权保护的音频",
	"copyright":                "请检查素材的版权许可",
	"content_policy":           "内容审核未通过",
	"real_person":              "请检查素材中的真人信息",
	"invalid_media_url":        "请使用可公开访问的素材链接",
	"media_download_failed":    "素材读取失败",
	"media_access_denied":      "无法访问素材",
	"media_upload_failed":      "素材上传失败",
	"unsupported_frames":       "当前模型不支持指定的首尾帧",
	"adaptive_required":        "请使用自适应画幅",
	"invalid_aspect_ratio":     "画幅不受支持",
	"total_video_duration":     "请检查参考视频总时长",
	"invalid_video_duration":   "请检查参考视频时长",
	"invalid_video_resolution": "参考视频分辨率不受支持",
}

func (s snapshot) result(expected, key string) (contract.Result, error) {
	if s.ID == "" {
		s.ID = s.TaskID
	}
	if s.ID == "" && len(s.Error) != 0 && string(s.Error) != "null" {
		// 有些网关用 HTTP 200 返回错误对象。没有任务号时仍按受理结果未知处理。
		return contract.Result{}, s.withCause(key, errors.New("视频服务未返回任务编号"))
	}
	if !taskID.MatchString(s.ID) || (expected != "" && s.ID != expected) || (s.TaskID != "" && s.TaskID != s.ID) {
		return contract.Result{}, errors.New("视频任务编号异常")
	}
	result := contract.Result{ID: s.ID, Status: s.Status}
	switch s.Status {
	case "queued", "in_progress":
		if s.Progress > 0 && s.Progress <= 100 {
			result.Progress = min(99, int(s.Progress))
		}
	case "failed":
		result.Code, result.ErrorType, result.Message = s.details(key)
		if result.Code == "" {
			result.Code = "task_failed"
		}
		if result.Message == "" {
			result.Message = failureText[result.Code]
			if result.Message == "" {
				result.Message = "视频生成失败，渠道未返回具体说明"
			}
		}
	case "completed":
		if s.URL != "/v1/videos/"+s.ID+"/content" && !validCDN(s.URL) {
			if !mediaURL(s.URL) {
				return contract.Result{}, errors.New("视频交付地址不可用")
			}
			// 白名单直链的域名由供应商决定。让 Artship 自身代理，本站只请求固定的受信域名。
			s.URL = "/v1/videos/" + s.ID + "/content"
		}
		result.URL = s.URL
		result.Progress = 100
	default:
		return contract.Result{}, errors.New("未知的视频任务状态")
	}
	return result, nil
}

func (p *provider) Submit(ctx context.Context, key string, req contract.Request) (contract.Result, error) {
	// 相同规范化数据才能复用价格快照，提交时不再拼接额外参数。
	n, err := p.Normalize(req.Body, false)
	if err != nil || !bytes.Equal(n.Body, req.Body) || n.Model != req.Model || n.Ratio != req.Ratio || n.Reference != req.Reference || n.Seconds != req.Seconds || n.Resolution != req.Resolution {
		return contract.Result{}, fmt.Errorf("%w，视频参数与计费用量不一致", contract.ErrRejected)
	}
	var s snapshot
	if strings.TrimSpace(key) == "" {
		return contract.Result{}, fmt.Errorf("%w，未设置渠道凭据", contract.ErrRejected)
	}
	if err = p.api(ctx, key, "/v1/videos", req.Body, &s); err != nil {
		return contract.Result{}, err
	}
	return s.result("", key)
}

func (p *provider) Poll(ctx context.Context, key, id string) (contract.Result, error) {
	if !taskID.MatchString(id) {
		return contract.Result{}, errors.New("无效的任务编号")
	}
	var s snapshot
	if err := p.api(ctx, key, "/v1/videos/"+id, nil, &s); err != nil {
		return contract.Result{}, err
	}
	return s.result(id, key)
}
