package artship

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"sub2api-video-bridge/internal/contract"
)

type pricingRule struct {
	Plugin string `json:"plugin_key"`
	Mode   string `json:"billing_mode"`
	Expr   string `json:"billing_expr"`
}
type pricingRow struct {
	Model string `json:"model_name"`
	pricingRule
	Variants []pricingRule `json:"billing_plugin_variants"`
}

// 按价表发布的语法逐项消费。遇到未知条件、重叠档或尾部未解析的内容就关闭该模型，绝不执行远端表达式。
var branch = regexp.MustCompile(`^u\("resolution"\)\s*==\s*"(360p|480p|720p|1080p|4k)"(?:\s*&&\s*u\("with_reference_video"\)\s*(==|!=)\s*true)?\s*\?\s*tier\("[a-z0-9_]+",\s*(u\("seconds"\)\s*\*\s*)?([0-9]{1,7}(?:\.[0-9]{1,8})?)\)\s*:\s*`)
var defaultBranch = regexp.MustCompile(`^tier\("unsupported_resolution",\s*(?:u\("seconds"\)\s*\*\s*)?0(?:\.0+)?\)$`)

// 公开价表说明给出普通生成时长。目录和两种入口共用同一约束，零值代表未公布范围。
type durationRange struct{ min, max int }

func generationDuration(base string) durationRange {
	switch base {
	case "omni-flash-1.2":
		return durationRange{3, 15}
	case "seedance-2.0", "seedance-2.0-mini", "seedance-2.0-fast":
		return durationRange{4, 15}
	case "seedance-2.5", "seedance-2.5-flash", "seedance-2.6", "seedance-2.6-flash", "muse-video-2.0":
		return durationRange{4, 30}
	case "kling4.5", "happywan":
		return durationRange{4, 45}
	default:
		return durationRange{}
	}
}

func (d durationRange) label() string {
	if d.max == 0 {
		return "正整数秒，普通生成默认 5 秒，范围以渠道为准"
	}
	return fmt.Sprintf("%d–%d 秒", d.min, d.max)
}

// 不带参考条件的通用价只说明价格相同，不能据此判断模型接受视频输入。
func purchasable(base, resolution string, reference bool) bool {
	switch base {
	case "omni-flash-1.2":
		return !reference && resolution != "480p"
	case "kling4.5":
		return !reference
	case "muse-video-2.0":
		return resolution == "720p"
	default:
		return true
	}
}

func tiers(row pricingRow) []contract.Tier {
	base := strings.TrimSuffix(row.Model, "-eco")
	duration := generationDuration(base).label()
	rule := row.pricingRule
	if len(row.Variants) > 0 {
		// 有专属计价时不能回退到同名模型或其他插件的价格。
		found := false
		for _, candidate := range row.Variants {
			if candidate.Plugin == "seedance-relay" {
				if found {
					return nil
				}
				rule, found = candidate, true
			}
		}
		if !found {
			return nil
		}
	}
	if rule.Mode != "tiered_expr" || len(rule.Expr) > 8192 {
		return nil
	}
	expr := strings.TrimSpace(rule.Expr)
	var result []contract.Tier
	seen := map[string]bool{}
	for !defaultBranch.MatchString(expr) {
		m := branch.FindStringSubmatch(expr)
		if m == nil {
			return nil
		}
		expr = expr[len(m[0]):]
		unit := "task"
		if m[3] != "" {
			unit = "second"
		}
		if len(result) > 0 && result[0].Unit != unit {
			return nil
		}
		for _, ref := range []bool{false, true} {
			if ref && m[2] == "!=" || !ref && m[2] == "==" {
				continue
			}
			k := m[1]
			if ref {
				k += "_ref"
			}
			if seen[k] {
				return nil
			}
			seen[k] = true
			if strings.Trim(m[4], "0.") == "" || !purchasable(base, m[1], ref) {
				continue
			}
			result = append(result, contract.Tier{
				Model: row.Model, Resolution: m[1], Reference: ref,
				Unit: unit, Price: m[4], Duration: duration,
			})
		}
	}
	return result
}

func (p *provider) Catalog(ctx context.Context, key string) ([]contract.Tier, error) {
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	var prices struct {
		Success bool         `json:"success"`
		Data    []pricingRow `json:"data"`
	}
	if err := p.api(ctx, key, "/v1/models", nil, &models); err != nil {
		return nil, err
	}
	if models.Data == nil {
		return nil, errors.New("模型列表格式异常")
	}
	// 公开价表独立获取，不向此端点传递渠道 Key。价格仅代表采购基准，由站长核对渠道倍率。
	if err := p.api(ctx, "", "/api/pricing", nil, &prices); err != nil {
		return nil, err
	}
	if !prices.Success || prices.Data == nil {
		return nil, errors.New("价表格式异常")
	}
	allowed := map[string]bool{}
	for _, model := range models.Data {
		if slices.Contains(modelNames, strings.TrimSuffix(model.ID, "-eco")) {
			allowed[model.ID] = true
		}
	}
	result := []contract.Tier{}
	seen := map[string]bool{}
	for _, row := range prices.Data {
		if !allowed[row.Model] {
			continue
		}
		if seen[row.Model] {
			return nil, errors.New("价表包含重复模型")
		}
		seen[row.Model] = true
		result = append(result, tiers(row)...)
	}
	slices.SortFunc(result, func(a, b contract.Tier) int {
		if a.Model != b.Model {
			return strings.Compare(a.Model, b.Model)
		}
		if a.Resolution != b.Resolution {
			return slices.Index(resolutions, a.Resolution) - slices.Index(resolutions, b.Resolution)
		}
		if a.Reference == b.Reference {
			return 0
		}
		if a.Reference {
			return 1
		}
		return -1
	})
	return result, nil
}
