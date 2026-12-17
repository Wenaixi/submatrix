package check

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/goccy/go-yaml"
)

// loadGroupHistory 读取某组上一轮的历史节点池（groups/<组名>/history.yaml）。
//
// 历史池里是「测过、有健康分但没出线」的节点。把它们并入下一轮检测重新评估，
// 是因为上一轮可能只是网络抖动、或速度略低于当时的门槛。不并入的话，
// 每轮检测都从订阅源重新开始，跨轮次的评分积累就白费了——
// 这正是组配置里 use-history-result 这个开关存在的意义。
//
// 放在 check 包而不是 save 包：save 导入 check（SaveGroup 吃 []check.Result），
// 反向导入会形成循环。这里只借用 save/method 定位产物目录，它不依赖 check。
func loadGroupHistory(groupName string) []map[string]any {
	if groupName == "" {
		return nil
	}
	saver, err := method.NewLocalSaver()
	if err != nil {
		slog.Debug("历史节点池：无法定位产物目录，跳过并入", "组", groupName, "err", err)
		return nil
	}

	path := filepath.Join(saver.OutputPath, "groups", groupName, "history.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		// 首次检测、上一轮零可用时都没有该文件，属正常情况
		return nil
	}

	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		slog.Warn("历史节点池解析失败，本轮跳过并入", "组", groupName, "err", err)
		return nil
	}

	out := make([]map[string]any, 0, len(doc.Proxies))
	for _, p := range doc.Proxies {
		if p == nil {
			continue
		}
		// 这三个字段记录的是「上一轮为什么没出线」。原样带进新一轮会被
		// distributeJobs 当成「协议被过滤」直接放行（skipped 直通），
		// 等于把「上轮失败」伪造成「本轮通过」。
		delete(p, "_state")
		delete(p, "_state_reason")
		delete(p, "skipped")
		// history_score 刻意保留：scoreAndRecycle 靠它给节点续命。
		// 名字必须还原成机场原名再参与新一轮：history.yaml 里存的是上一轮的
		// **成品名**（形如 🇭🇰香港HK²_1|免费A），若原样当原始名喂给命名链，
		// 新一轮会把国家/角标/后缀再拼一遍，得到
		// 🇭🇰香港HK²_1|免费A|HK²|免费A 这种滚雪球名字。
		// raw_name 是机场原始名，落盘时保留着，用它覆盖最准确。
		if raw, ok := p["raw_name"].(string); ok && raw != "" {
			p["name"] = raw
		}
		// history_score 归一成 int：goccy 把 YAML 整数解成 uint64，
		// 而 scoreAndRecycle 用 p["history_score"].(int) 读它 ——
		// 类型不匹配会静默拿到 0，历史分数等于白存，衰减机制也就失效了。
		if v, ok := p["history_score"]; ok {
			p["history_score"] = normalizeHistoryScore(v)
		}
		if name, _ := p["name"].(string); name == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

// normalizeHistoryScore 把 YAML 解出来的任意数值类型转成 int。
// 认不出来就返回 0，与「没有历史分」等价。
func normalizeHistoryScore(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int8:
		return int(n)
	case int16:
		return int(n)
	case int32:
		return int(n)
	case int64:
		return int(n)
	case uint:
		return int(n)
	case uint8:
		return int(n)
	case uint16:
		return int(n)
	case uint32:
		return int(n)
	case uint64:
		return int(n)
	case float32:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

// trustedHistoryKey 是历史节点的内部可信标记键，值为本实例随机令牌。
//
// 历史节点带有 history_score 与 raw_name，这两个字段在入站清洗时会被删除
// （防订阅源伪造）。merge 入组时以 ProxyChecker 实例的随机令牌打标，清洗仅当
// 标记值等于该实例令牌才保留两键并随即删标记。bool_true 等自带值一律不命中。
// 键名带下划线前缀：save 层的 stripInternalState 会剥除所有 _ 前缀键，不进产物。
const trustedHistoryKey = "_trusted_history"

// mergeHistoryPool 把历史节点并入本轮候选池，按物理指纹去重，并按当前组协议过滤重打 skipped。
//
// 本轮订阅源带来的节点优先：同一个节点如果这次也拉到了，用新鲜数据
// （端口/凭据/SNI 可能已经变了），历史那份直接丢弃。只有本轮没拉到的
// 历史节点才补进来。
//
// 历史节点上一轮没被生成时没有 skipped 标记。若本轮组过滤了其协议，
// 必须重打 skipped，否则它会走完整检测误进入 all.yaml。
func mergeHistoryPoolWithGroupToken(current []map[string]any, history []map[string]any, grp config.ResolvedGroupConfig, trustedToken string) []map[string]any {
	if len(history) == 0 {
		return current
	}
	seen := make(map[string]struct{}, len(current)+len(history))
	for _, p := range current {
		seen[utils.GenerateProxyKey(p)] = struct{}{}
	}
	merged := current
	added := 0
	skippedAdded := 0
	for _, p := range history {
		key := utils.GenerateProxyKey(p)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		// 打可信标记：本节节点来自本机 history.yaml（见 loadGroupHistory），
		// 其 history_score 与 raw_name 是上一轮检测的真实记录，须在入站清洗时保留。
		// 标记值为本实例随机令牌；订阅源自带 bool/猜测值会在清洗时被删并删两键。
		// 令牌为空（无实例上下文的历史合并，如单元直调）时不打标，清洗走默认删键。
		if trustedToken != "" {
			p[trustedHistoryKey] = trustedToken
		}
		if pType, _ := p["type"].(string); grp.MatchesProtocol(pType) {
			p["skipped"] = true
			p["_state"] = "skipped"
			p["_state_reason"] = "协议命中本轮过滤"
			skippedAdded++
		}
		merged = append(merged, p)
		added++
	}
	if added > 0 {
		slog.Info("已并入历史节点", "数量", added, "其中本轮过滤跳过", skippedAdded, "历史池总数", len(history))
	}
	return merged
}

func mergeHistoryPoolWithGroup(current []map[string]any, history []map[string]any, grp config.ResolvedGroupConfig) []map[string]any {
	return mergeHistoryPoolWithGroupToken(current, history, grp, "")
}

func mergeHistoryPool(current []map[string]any, history []map[string]any) []map[string]any {
	return mergeHistoryPoolWithGroup(current, history, config.ResolvedGroupConfig{})
}
