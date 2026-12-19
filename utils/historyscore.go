package utils

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// NormalizeHistoryScore 把历史节点分数归一成 int，是整个仓库的唯一口径。
//
// 历史池的分数来自 YAML/JSON 反序列化，同一份数据在不同代码路径里可能是
// int、uint64、float64、json.Number 或字符串。此前三处各自实现且互不一致
// （字符串在一处当 0、一处按 ParseFloat 取值、一处当缺失），同一节点在不同
// 阶段会得到不同分数；浮点 NaN 还会破坏排序的严格弱序。
//
// 归一规则：
//   - 各宽度有符号/无符号整数按值返回，超出平台 int 范围即不识别；
//   - 浮点只接受有限整值：64.0 → 64，64.5 / NaN / ±Inf → 不识别；
//   - 字符串去空白后按十进制数解析，非数值或非整值不识别；
//   - json.Number 先按整数解析，失败再按浮点同口径；
//   - 其它类型（nil/map/bool 等）不识别。
//
// ok=false 表示「没有可信分数」，调用方按缺失处理（排序按 0，评分回默认值），
// 不要把它当成真实的 0 分。
func NormalizeHistoryScore(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int8:
		return int(n), true
	case int16:
		return int(n), true
	case int32:
		return int(n), true
	case int64:
		return narrowInt64(n)
	case uint:
		return narrowUint64(uint64(n))
	case uint8:
		return int(n), true
	case uint16:
		return int(n), true
	case uint32:
		return narrowUint64(uint64(n))
	case uint64:
		return narrowUint64(n)
	case float32:
		return finiteScoreInt(float64(n))
	case float64:
		return finiteScoreInt(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return narrowInt64(i)
		}
		f, err := n.Float64()
		if err != nil {
			return 0, false
		}
		return finiteScoreInt(f)
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return 0, false
		}
		return finiteScoreInt(f)
	default:
		return 0, false
	}
}

// finiteScoreInt 只接受有限整值浮点，NaN/Inf/带小数部分的一律不识别。
func finiteScoreInt(f float64) (int, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, false
	}
	// 上界用 >=：math.MaxInt 转 float64 会向上取整成 2^63，
	// 恰好等于它的值再转 int 会溢出。
	if f < float64(math.MinInt) || f >= float64(math.MaxInt) {
		return 0, false
	}
	return int(f), true
}
