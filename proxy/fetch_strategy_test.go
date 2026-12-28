package proxies

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// TestBuildFetchStrategiesTriState 回归 proxyconf-8：
// 显式空 fetch-proxy 表示「强制直连」，策略里不得再混入 system-proxy 或 ghproxy 改写。
// 旧实现把「继承」与「显式空」都压成空串，只要 system-proxy 可用就先走它。
func TestBuildFetchStrategiesTriState(t *testing.T) {
	oldSys := utils.IsSysProxyAvailable.Load()
	oldGh := utils.IsGhProxyAvailable.Load()
	utils.IsSysProxyAvailable.Store(true)
	utils.IsGhProxyAvailable.Store(true)
	t.Cleanup(func() {
		utils.IsSysProxyAvailable.Store(oldSys)
		utils.IsGhProxyAvailable.Store(oldGh)
	})

	conf := &config.Config{SystemProxy: "http://sys:7890"}
	const target = "https://sub.example.com/sub.yaml"

	// 继承态：system-proxy → ghproxy 改写 → 直连兜底，三条都在。
	inherit := buildFetchStrategies(target, "", false, conf)
	if len(inherit) != 3 {
		t.Fatalf("继承态应有 3 条策略，实际 %d: %+v", len(inherit), inherit)
	}
	if !inherit[0].useProxy {
		t.Fatal("继承态应优先尝试 system-proxy")
	}

	// 显式空串：强制直连，只剩一条且不走代理、不做 ghproxy 改写。
	forced := buildFetchStrategies(target, "", true, conf)
	if len(forced) != 1 {
		t.Fatalf("强制直连应只有 1 条策略，实际 %d: %+v", len(forced), forced)
	}
	if forced[0].useProxy {
		t.Fatal("强制直连不得走 system-proxy")
	}
	if got := forced[0].urlFunc(target); got != target {
		t.Fatalf("强制直连必须是原始地址（不得混入 ghproxy 改写），得到 %q", got)
	}

	// 显式非空：只走该代理，同样不混入其它策略。
	explicit := buildFetchStrategies(target, "http://explicit:1080", true, conf)
	if len(explicit) != 1 || !explicit[0].useProxy {
		t.Fatalf("显式代理应只有一条代理策略，实际 %+v", explicit)
	}

	// 回环字面量：任何配置下都硬直连，不交给上游代理。
	loop := buildFetchStrategies("http://127.0.0.1:8199/group/a/all.yaml", "http://explicit:1080", true, conf)
	if len(loop) != 1 || loop[0].useProxy {
		t.Fatalf("回环地址必须硬直连，实际 %+v", loop)
	}
}
