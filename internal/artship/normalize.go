// Package artship 对接 Artship 公开视频接口。协议兼容基线为 New API 任务插件 1.9.0。
package artship

import (
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"sub2api-video-bridge/internal/contract"
)

// 模型名称不代表渠道实际可用，售卖条件还包括 Key 权限和有效价目。
var modelNames = []string{
	"seedance-2.0-mini", "seedance-2.0-fast", "seedance-2.5-flash",
	"seedance-2.0", "seedance-2.5", "MiniMax-H3", "happywan", "kling4.5", "magi-2",
	"seedance-2.6", "seedance-2.6-flash", "muse-video-2.0", "omni-flash-1.2",
}

var resolutions = []string{"360p", "480p", "720p", "1080p", "4k"}
var arkFlags = regexp.MustCompile(`(?i)(^|[\s\p{Z}])--(duration|dur|resolution|rs|ratio|rt|frames|fps|seed|watermark|wm|camerafixed|cf)([\s\p{Z}]|=|$)`)

type object = map[string]any

func mediaURL(value any) bool {
	s, ok := value.(string)
	if !ok || strings.IndexFunc(s, unicode.IsSpace) >= 0 {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https")
}

func only(o object, names ...string) bool {
	for k := range o {
		if !slices.Contains(names, k) {
			return false
		}
	}
	return true
}

func fromArk(src object) (object, error) {
	if !only(src, "model", "content", "duration", "resolution", "ratio", "generate_audio", "omni_reference_task_type") {
		return nil, errors.New("方舟请求包含不支持的参数")
	}
	content, _ := src["content"].([]any)
	if len(content) == 0 {
		return nil, errors.New("content 不能为空")
	}
	out := object{}
	for k, v := range src {
		switch k {
		case "content":
			continue
		case "ratio":
			k = "aspect_ratio"
		}
		out[k] = v
	}
	var texts []string
	var implicit, refs bool
	for _, v := range content {
		item, _ := v.(object)
		kind, _ := item["type"].(string)
		if kind == "text" {
			s, ok := item["text"].(string)
			if !ok || !only(item, "type", "text") {
				return nil, errors.New("无效的文本项")
			}
			// 旧版方舟的提示词标记可能覆盖时长等已计费参数。
			if arkFlags.MatchString(s) {
				return nil, errors.New("请使用顶层的 duration、resolution 和 ratio 参数")
			}
			texts = append(texts, s)
			continue
		}
		field := map[string]string{"image_url": "images", "video_url": "videos", "audio_url": "audios"}[kind]
		media, _ := item[kind].(object)
		if field == "" || !only(item, "type", "role", kind) || !only(media, "url") || !mediaURL(media["url"]) {
			return nil, errors.New("方舟素材类型或地址无效")
		}
		role, ok := item["role"]
		if !ok && kind == "image_url" {
			role = "first_frame"
			implicit = true
		}
		if kind == "image_url" && (role == "first_frame" || role == "last_frame") {
			name := role.(string)
			if out[name] != nil {
				return nil, errors.New("首尾帧不能重复")
			}
			out[name] = media["url"]
		} else {
			if role != "reference_"+strings.TrimSuffix(kind, "_url") {
				return nil, errors.New("无效的素材 role")
			}
			refs = true
			list, _ := out[field].([]any)
			out[field] = append(list, media["url"])
		}
	}
	if out["last_frame"] != nil && (implicit || out["first_frame"] == nil) {
		return nil, errors.New("指定尾帧时需要显式指定首帧")
	}
	if out["first_frame"] != nil && refs {
		return nil, errors.New("方舟首尾帧不能与参考素材混用")
	}
	text := strings.Join(texts, "\n")
	if strings.TrimSpace(text) == "" && out["first_frame"] == nil && !refs {
		return nil, errors.New("请提交文本或素材")
	}
	out["prompt"] = text
	return out, nil
}

func (p *provider) Normalize(raw []byte, ark bool) (contract.Request, error) {
	var src object
	if !utf8.Valid(raw) || json.Unmarshal(raw, &src) != nil || src == nil {
		return contract.Request{}, errors.New("请求体必须是 JSON 对象")
	}
	if ark {
		var err error
		if src, err = fromArk(src); err != nil {
			return contract.Request{}, err
		}
	}
	return normalize(src)
}

func normalize(src object) (contract.Request, error) {
	var zero contract.Request
	model, _ := src["model"].(string)
	prompt, ok := src["prompt"].(string)
	base := strings.TrimSuffix(model, "-eco")
	if !ok || !slices.Contains(modelNames, base) {
		return zero, errors.New("请提供受支持的模型和字符串 prompt")
	}
	mode := src["omni_reference_task_type"]
	edit := mode == "edit" || mode == "extend"
	if mode != nil && !edit && mode != "auto" && mode != "reference" {
		return zero, errors.New("无效的 omni_reference_task_type")
	}
	duration, exists := src["duration"]
	if !exists {
		if edit {
			return zero, errors.New("编辑和延长视频需要指定 duration")
		}
		duration = float64(5)
	}
	seconds, ok := duration.(float64)
	if !ok || seconds <= 0 || seconds > math.MaxInt32 || math.Trunc(seconds) != seconds {
		return zero, errors.New("duration 必须为正整数秒")
	}
	// 编辑按原片时长，延长按新增时长，均不套用普通生成的成片时长范围。
	if !edit {
		d := generationDuration(base)
		if d.max != 0 && (int(seconds) < d.min || int(seconds) > d.max) {
			return zero, errors.New("普通生成的 duration 必须为 " + d.label())
		}
	}
	resolution := "720p"
	if base == "kling4.5" {
		resolution = "480p"
	}
	if v, ok := src["resolution"]; ok {
		resolution, _ = v.(string)
	}
	if !slices.Contains(resolutions, resolution) {
		return zero, errors.New("不支持该分辨率")
	}
	ratio := "16:9"
	if edit {
		ratio = "adaptive"
	}
	if v, ok := src["aspect_ratio"]; ok {
		ratio, _ = v.(string)
	}
	if ratio == "" {
		return zero, errors.New("画幅必须是非空字符串")
	}
	audio, exists := src["generate_audio"]
	if !exists {
		audio = true
	}
	if _, ok := audio.(bool); !ok {
		return zero, errors.New("generate_audio 必须是布尔值")
	}
	// 计价与提交始终使用同一组显式值，不转发客户端额外的字段。
	body := object{"model": model, "prompt": prompt, "duration": int(seconds), "resolution": resolution, "aspect_ratio": ratio, "generate_audio": audio}
	counts := map[string]int{}
	for _, field := range []string{"images", "videos", "audios"} {
		v, present := src[field]
		if !present {
			continue
		}
		list, ok := v.([]any)
		if !ok {
			return zero, errors.New("参考素材必须是 URL 数组")
		}
		for _, s := range list {
			if !mediaURL(s) {
				return zero, errors.New("参考素材地址无效")
			}
		}
		counts[field] = len(list)
		body[field] = list
	}
	for _, field := range []string{"first_frame", "last_frame"} {
		if v := src[field]; v != nil {
			if !mediaURL(v) {
				return zero, errors.New("首尾帧地址无效")
			}
			body[field] = v
		}
	}
	if base == "omni-flash-1.2" {
		n := counts["images"]
		if body["last_frame"] != nil || counts["videos"] > 0 || counts["audios"] > 0 || (body["first_frame"] != nil && n != 0) || (body["first_frame"] == nil && (n < 1 || n > 7)) {
			return zero, errors.New("Omni 仅支持一张首帧或 1 至 7 张参考图")
		}
		if strings.TrimSpace(prompt) == "" || (ratio != "16:9" && ratio != "9:16") || resolution == "480p" {
			return zero, errors.New("请检查 Omni 提示词、画幅和分辨率")
		}
	}
	if edit {
		if strings.TrimSpace(prompt) == "" || counts["videos"] != 1 || counts["images"]+counts["audios"] > 0 || body["first_frame"] != nil || body["last_frame"] != nil || ratio != "adaptive" {
			return zero, errors.New("编辑和延长仅支持非空提示词、一个原视频和自适应画幅")
		}
		body["omni_reference_task_type"] = mode
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return zero, errors.New("请求体无法编码")
	}
	return contract.Request{Model: model, Resolution: resolution, Ratio: ratio, Reference: counts["videos"] > 0, Seconds: int(seconds), Body: payload}, nil
}
