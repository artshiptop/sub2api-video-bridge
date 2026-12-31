package artship

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestProtocolParity(t *testing.T) {
	p := New()
	for _, base := range modelNames {
		for _, suffix := range []string{"", "-eco"} {
			model := base + suffix
			wantResolution := "720p"
			if base == "kling4.5" {
				wantResolution = "480p"
			}
			for _, resolution := range append([]string{""}, resolutions...) {
				open := object{"model": model, "prompt": "月亮\n海面", "seconds": 9, "size": "unused"}
				ark := object{"model": model, "content": []object{{"type": "text", "text": "月亮"}, {"type": "text", "text": "海面"}}}
				if resolution != "" {
					open["resolution"], ark["resolution"] = resolution, resolution
					open["generate_audio"], ark["generate_audio"] = false, false
					wantResolution = resolution
				}
				if base == "omni-flash-1.2" {
					const src = "https://example.org/frame.png"
					open["first_frame"] = src
					ark["content"] = append(ark["content"].([]object), object{"type": "image_url", "image_url": object{"url": src}})
				}
				a, _ := json.Marshal(open)
				b, _ := json.Marshal(ark)
				first, e1 := p.Normalize(a, false)
				second, e2 := p.Normalize(b, true)
				if base == "omni-flash-1.2" && resolution == "480p" {
					if e1 == nil || e2 == nil {
						t.Fatal("不应允许 Omni 480p")
					}
					continue
				}
				if e1 != nil || e2 != nil || !bytes.Equal(first.Body, second.Body) || first.Model != model ||
					first.Resolution != wantResolution || first.Seconds != 5 || first.Reference {
					t.Fatalf("协议不一致 %s/%s %v %v", model, resolution, e1, e2)
				}
				var sent object
				if json.Unmarshal(first.Body, &sent) != nil || sent["generate_audio"] != (resolution == "") || sent["seconds"] != nil || sent["size"] != nil || sent["duration"] != float64(5) {
					t.Fatal("默认值或未知参数处理不符合约定")
				}
			}
		}
	}
}

func TestEditAndExtend(t *testing.T) {
	for _, mode := range []string{"edit", "extend"} {
		open := `{"model":"seedance-2.5","prompt":"海","duration":9,"videos":["https://example.org/v.mp4"],"omni_reference_task_type":"` + mode + `"}`
		ark := `{"model":"seedance-2.5","duration":9,"content":[{"type":"text","text":"海"},{"type":"video_url","video_url":{"url":"https://example.org/v.mp4"},"role":"reference_video"}],"omni_reference_task_type":"` + mode + `"}`
		p := New()
		first, e1 := p.Normalize([]byte(open), false)
		second, e2 := p.Normalize([]byte(ark), true)
		if e1 != nil || e2 != nil || !bytes.Equal(first.Body, second.Body) || first.Seconds != 9 || !first.Reference || !strings.Contains(string(first.Body), `"aspect_ratio":"adaptive"`) {
			t.Fatalf("编辑或延长请求不一致 %v %v", e1, e2)
		}
		for _, x := range []string{
			strings.Replace(open, `"duration":9,`, "", 1),
			strings.Replace(open, `"duration":9`, `"duration":9,"images":["https://example.org/image"]`, 1),
			strings.Replace(open, `"duration":9`, `"duration":9,"aspect_ratio":"16:9"`, 1),
		} {
			if _, err := p.Normalize([]byte(x), false); err == nil {
				t.Fatal("接受了不完整的编辑请求")
			}
		}
	}
}

func TestParameterRejection(t *testing.T) {
	p := New()
	for _, field := range []string{`"duration":0`, `"duration":null`, `"duration":"4"`, `"duration":1.2`, `"generate_audio":null`, `"resolution":"2k"`, `"videos":null`, `"videos":[{}]`, `"last_frame":"assetid"`, `"omni_reference_task_type":{}`} {
		if _, err := p.Normalize([]byte(`{"model":"seedance-2.0","prompt":"hello",`+field+`}`), false); err == nil {
			t.Error("接受了无效参数", field)
		}
	}
	for _, x := range []string{
		`"content":[{"type":"text","text":"Hello --dur=7"}]`,
		`"content":[{"type":"text","text":"x"}],"size":"1080p"`,
		`"content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://example.org/p"}}]`,
		`"content":[{"type":"video_url","video_url":{"url":"https://example.org/p"}}]`,
		`"content":[{"type":"image_url","image_url":{"url":"https://example.org/p"}},{"type":"image_url","image_url":{"url":"https://example.org/p"},"role":"reference_image"}]`,
		`"content":[{"type":"image_url","image_url":{"url":"https://example.org/p","meta":{}}}]`,
		`"content":[{"type":"image_url","image_url":{"url":"https://example.org/p"},"role":[] }]`,
		`"content":[{"type":"text","text":"  "}]`,
	} {
		if _, e := p.Normalize([]byte(`{"model":"seedance-2.0",`+x+`}`), true); e == nil {
			t.Error("接受了无效的方舟请求", x)
		}
	}
}

func TestOrdinaryGenerationDuration(t *testing.T) {
	p := New()
	for _, tc := range []struct {
		bases    []string
		min, max int
	}{
		{[]string{"omni-flash-1.2"}, 3, 15},
		{[]string{"seedance-2.0", "seedance-2.0-mini", "seedance-2.0-fast"}, 4, 15},
		{[]string{"seedance-2.5", "seedance-2.5-flash", "seedance-2.6", "seedance-2.6-flash", "muse-video-2.0"}, 4, 30},
		{[]string{"kling4.5", "happywan"}, 4, 45},
		{[]string{"MiniMax-H3", "magi-2"}, 1, 2147483647},
	} {
		for _, base := range tc.bases {
			for _, extra := range []string{"", "-eco"} {
				for _, seconds := range []int{tc.min - 1, tc.min, tc.max, tc.max + 1} {
					model := base + extra
					open := object{"model": model, "prompt": "海", "duration": seconds}
					ark := object{"model": model, "content": []object{{"type": "text", "text": "海"}}, "duration": seconds}
					if base == "omni-flash-1.2" {
						const src = "https://example.org/frame.png"
						open["images"] = []string{src}
						ark["content"] = append(ark["content"].([]object), object{"type": "image_url", "role": "reference_image", "image_url": object{"url": src}})
					}
					for i, src := range []object{open, ark} {
						raw, _ := json.Marshal(src)
						got, err := p.Normalize(raw, i == 1)
						ok := seconds >= tc.min && seconds <= tc.max
						if ok != (err == nil) || ok && got.Seconds != seconds {
							t.Errorf("%s %d 秒，方舟 %v，时长校验异常 %v", model, seconds, i == 1, err)
						}
					}
				}
			}
		}
	}
}

func TestSourceDurationIndependentOfGeneration(t *testing.T) {
	p := New()
	for _, mode := range []string{"edit", "extend", "reference", "auto"} {
		src := object{"model": "seedance-2.5", "prompt": "海", "videos": []string{"https://example.org/source.mp4"}, "duration": 2, "omni_reference_task_type": mode}
		raw, _ := json.Marshal(src)
		got, err := p.Normalize(raw, false)
		want := mode == "edit" || mode == "extend"
		if want != (err == nil) || want && got.Seconds != 2 {
			t.Errorf("%s 模式时长错误 %v", mode, err)
		}
	}
}
