package artship

import (
	"context"
	"flag"
	"slices"
	"strings"
	"testing"
	"time"
)

// 这是只读的公开价表检查，不查询 Key 权限，不提交任务，不依赖用户凭据。
var publicPricing = flag.Bool("public-pricing", false, "核对 Artship 当前公开价表")

func TestPublicPricing(t *testing.T) {
	if !*publicPricing {
		t.Skip("仅在指定 -public-pricing 后访问公开价表")
	}
	var prices struct {
		Success bool         `json:"success"`
		Data    []pricingRow `json:"data"`
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := New().(*provider).api(ctx, "", "/api/pricing", nil, &prices); err != nil {
		t.Fatal(err)
	}
	if !prices.Success || len(prices.Data) == 0 {
		t.Fatal("公开价表不可用")
	}
	var matched, count int
	for _, m := range prices.Data {
		if !slices.Contains(modelNames, strings.TrimSuffix(m.Model, "-eco")) {
			continue
		}
		matched++
		n := len(tiers(m))
		if n == 0 {
			t.Errorf("%s 的公开价表未识别", m.Model)
		}
		count += n
	}
	if matched == 0 {
		t.Fatal("无匹配的视频模型")
	}
	t.Logf("公开价表匹配 %d 个模型，解析出 %d 条含参考类型的档位。", matched, count)
}
