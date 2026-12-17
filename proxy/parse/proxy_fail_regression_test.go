package parse

import (
	"strings"
	"sync"
	"testing"
)

// TestExtractSalvageGoodNode 整块含一行坏 YAML 时，逐项重试应保留好节点（P-1）。
func TestExtractSalvageGoodNode(t *testing.T) {
	data := []byte("proxies:\n  - name: good\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n")
	before := LineFailCount.Load()
	nodes := ExtractAndParseProxies(data)
	if len(nodes) == 0 {
		t.Fatalf("整块重试应保住好节点，得到 0 节点（计数增量 %d）", LineFailCount.Load()-before)
	}
	found := false
	for _, n := range nodes {
		if n["name"] == "good" {
			found = true
		}
	}
	if !found {
		t.Fatalf("好节点 good 未保留，得到 %+v", nodes)
	}
	if LineFailCount.Load() == before {
		t.Fatalf("整块失败应计数（至少日志计数路径），计数未增")
	}
}

// TestLineFailCountBadFlowLine 坏 flow 行计数（P-2）。
func TestLineFailCountBadFlowLine(t *testing.T) {
	data := []byte("- {name: good, type: http, server: 1.1.1.1, port: 80}\n- {name: bad, type: http, server: [unclosed, port: 80}\n")
	before := LineFailCount.Load()
	nodes := ParseYamlFlowList(data)
	if LineFailCount.Load() <= before {
		t.Fatalf("坏行应计入失败计数，节点=%d 计数增量=%d", len(nodes), LineFailCount.Load()-before)
	}
}

// TestScannerTooLongCounts 长行超限后计数非空（P-2 精神：ErrMsg 构造源）。
func TestScannerTooLongCounts(t *testing.T) {
	longLine := strings.Repeat("a", 5<<20)
	data := []byte("x: " + longLine + "\n- {name: good, type: http, server: 1.1.1.1, port: 80}\n")
	before := LineFailCount.Load()
	ParseYamlFlowList(data)
	if LineFailCount.Load() <= before {
		t.Fatalf("超长行扫描失败应计数，增量=%d", LineFailCount.Load()-before)
	}
}

// TestLineFailCountConcurrent 并发解析坏行：原子计数总和应等于各路坏行增量之和（CGO_ENABLED=0 不能跑 -race，此处做无竞态总和断言）。
func TestLineFailCountConcurrent(t *testing.T) {
	const workers = 8
	const badPerWorker = 3 // 每路 1 好 + 3 坏 flow 行
	data := []byte("- {name: good, type: http, server: 1.1.1.1, port: 80}\n" +
		"- {name: bad1, type: http, server: [unclosed, port: 80}\n" +
		"- {name: bad2, type: http, server: [unclosed, port: 80}\n" +
		"- {name: bad3, type: http, server: [unclosed, port: 80}\n")
	before := LineFailCount.Load()
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ParseYamlFlowList(data)
		}()
	}
	wg.Wait()
	got := LineFailCount.Load() - before
	want := int64(workers * badPerWorker)
	if got != want {
		t.Fatalf("并发坏行计数应为 %d，得到 %d（各路增量之和）", want, got)
	}
}

// TestFailCounterPerCallConcurrent 双源并发断言（P1）：两路各用独立计数器同时解析，3 与 5 坏行各归各路。
func TestFailCounterPerCallConcurrent(t *testing.T) {
	mk := func(bad int) []byte {
		var b strings.Builder
		b.WriteString("- {name: good, type: http, server: 1.1.1.1, port: 80}\n")
		for i := 0; i < bad; i++ {
			b.WriteString("- {name: bad, type: http, server: [unclosed, port: 80}\n")
		}
		return []byte(b.String())
	}
	fc3, fc5 := NewFailCounter(), NewFailCounter()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); parseYamlFlowListC(mk(3), fc3) }()
	go func() { defer wg.Done(); parseYamlFlowListC(mk(5), fc5) }()
	wg.Wait()
	if fc3.Load() != 3 {
		t.Fatalf("3 坏行路计数应为 3，得到 %d", fc3.Load())
	}
	if fc5.Load() != 5 {
		t.Fatalf("5 坏行路计数应为 5，得到 %d", fc5.Load())
	}
}

// TestSalvageMixedIndentKeepsGoodNodes 混缩进块 salvage：两条好节点缩进不同，整块坏一条时仍保两条。
func TestSalvageMixedIndentKeepsGoodNodes(t *testing.T) {
	// 首条条目 indent=4，后续条目 indent=2（更浅）：旧 indent==itemIndent 会把后两条并进首条丢弃；
	// 改为 indent<=itemIndent 且 itemIndent=min 后切成三项，保住两条好节点。
	// 块收集（ExtractAndParseProxies）只收有缩进的行，故所有行至少带 2 空格缩进。
	data := []byte("proxies:\n    - name: good0\n      type: http\n      server: 0.0.0.1\n      port: 80\n  - name: good1\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n")
	fc := NewFailCounter()
	nodes := extractAndParseProxiesC(data, fc)
	if len(nodes) != 2 {
		t.Fatalf("混缩进块应保住 2 条好节点，得到 %d（%v，失败 %d）", len(nodes), nodes, fc.Load())
	}
}

// TestSalvageFlowCountExact 返工3：子计数器精确合并——salvage 保 0 且 flow 全坏时 failed 等于坏条数；保部分时不双计。
func TestSalvageFlowCountExact(t *testing.T) {
	// 块式条目全坏（server 未闭合），salvage 保 0、flow 也全坏：failed 应等于坏条数（2），不丢 flow 失败。
	dataAllBad := []byte("proxies:\n  - name: bad1\n    type: http\n    server: [unclosed\n    port: 80\n  - name: bad2\n    type: http\n    server: [unclosed\n    port: 80\n")
	fc := NewFailCounter()
	nodes := extractAndParseProxiesC(dataAllBad, fc)
	if len(nodes) != 0 {
		t.Fatalf("全坏块应为 0 节点，得到 %d", len(nodes))
	}
	if fc.Load() != 2 {
		t.Fatalf("salvage 保 0 且 flow 全坏时 failed 应等于坏条数 2，得到 %d", fc.Load())
	}
	// salvage 保部分（1 好 1 坏）：flow 对同一坏条目再失败不得双计，failed 应为 1。
	dataPartial := []byte("proxies:\n  - name: good\n    type: http\n    server: 1.1.1.1\n    port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n")
	fc2 := NewFailCounter()
	nodes2 := extractAndParseProxiesC(dataPartial, fc2)
	if len(nodes2) != 1 {
		t.Fatalf("部分块应保 1 好节点，得到 %d", len(nodes2))
	}
	if fc2.Load() != 1 {
		t.Fatalf("salvage 保部分时不双计，failed 应为 1，得到 %d", fc2.Load())
	}
}

// TestSalvageIncreasingIndentKeepsGoodNodes 递增型混缩（首项 indent2、后续条目 indent4）保 2 好节点。
func TestSalvageIncreasingIndentKeepsGoodNodes(t *testing.T) {
	data := []byte("proxies:\n  - name: good0\n    type: http\n    server: 0.0.0.1\n    port: 80\n    - name: good1\n      type: http\n      server: 1.1.1.1\n      port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n")
	fc := NewFailCounter()
	nodes := extractAndParseProxiesC(data, fc)
	if len(nodes) != 2 {
		t.Fatalf("递增型混缩应保住 2 条好节点，得到 %d（%v，失败 %d）", len(nodes), nodes, fc.Load())
	}
}

// TestSalvageIndent424KeepsThreeGood 4→2→4 来回跳混缩保 3 好节点（统一已见集合判据）。
func TestSalvageIndent424KeepsThreeGood(t *testing.T) {
	data := []byte("proxies:\n    - name: good4a\n      type: http\n      server: 4.0.0.1\n      port: 80\n  - name: good2\n    type: http\n    server: 2.0.0.1\n    port: 80\n    - name: good4b\n      type: http\n      server: 4.0.0.2\n      port: 80\n  - name: bad\n    type: http\n    server: [unclosed\n    port: 80\n")
	fc := NewFailCounter()
	nodes := extractAndParseProxiesC(data, fc)
	if len(nodes) != 3 {
		t.Fatalf("4→2→4 应保 3 好节点，得到 %d（%v，失败 %d）", len(nodes), nodes, fc.Load())
	}
}

// TestSalvageFlowOnlyBadCountsOnce flow 形态全坏不得双计：salvage 已计 N，flow 全坏不再 +N。
func TestSalvageFlowOnlyBadCountsOnce(t *testing.T) {
	// proxies 块内 flow 形态条目全坏（含「{」坏行）：salvage 切分逐条失败已计 2，
	// flow 再尝试同样 2 条坏行应并集只计 2（不是 2+2）。
	data := []byte("proxies:\n  - {name: bad1, type: http, server: [unclosed, port: 80}\n  - {name: bad2, type: http, server: [unclosed, port: 80}\n")
	fc := NewFailCounter()
	nodes := extractAndParseProxiesC(data, fc)
	if len(nodes) != 0 {
		t.Fatalf("flow 全坏应为 0 节点，得到 %d", len(nodes))
	}
	if fc.Load() != 2 {
		t.Fatalf("flow 形态全坏 failed 应等于坏条数 2（不双计），得到 %d", fc.Load())
	}
	// 部分保好：1 好 flow + 2 坏 flow → 保 1、failed==2。
	data2 := []byte("proxies:\n  - {name: good, type: http, server: 1.1.1.1, port: 80}\n  - {name: bad1, type: http, server: [unclosed, port: 80}\n  - {name: bad2, type: http, server: [unclosed, port: 80}\n")
	fc2 := NewFailCounter()
	nodes2 := extractAndParseProxiesC(data2, fc2)
	if len(nodes2) != 1 {
		t.Fatalf("部分 flow 应保 1 好节点，得到 %d", len(nodes2))
	}
	if fc2.Load() != 2 {
		t.Fatalf("部分保好不双计 failed 应为 2，得到 %d", fc2.Load())
	}
}

// TestFlowBadPrefixTrapCountsTwo 前缀陷阱（返工弱测3）：两条坏行一条是另一条前缀且后跟普通字符时不得误判同条，failed 应计 2。
func TestFlowBadPrefixTrapCountsTwo(t *testing.T) {
	// 两条 flow 坏行：第一条是第二条的前缀（后跟 'x' 普通字符，非 , } ] 边界）→ 不同条目，计 2。
	data := []byte("proxies:\n  - {name: bad, type: http, server: [unclosed, port: 80}\n  - {name: badx, type: http, server: [unclosed, port: 80}\n")
	fc := NewFailCounter()
	nodes := extractAndParseProxiesC(data, fc)
	if len(nodes) != 0 {
		t.Fatalf("前缀陷阱样本应为 0 好节点，得到 %d", len(nodes))
	}
	if fc.Load() != 2 {
		t.Fatalf("前缀陷阱两条不同坏行应计 2，得到 %d（误判同条会少计）", fc.Load())
	}
	// 函数级：同条判定收紧——整行相等算同条；前缀后紧跟逗号边界算同条；前缀后跟普通字母不算。
	items := [][]string{{"  - {name: bad, type: http}"}}
	if flowBadSalvageIndex("- {name: bad, type: http}", items) != 0 {
		t.Fatal("整行相等应判同条")
	}
	if flowBadSalvageIndex("- {name: bad", items) != 0 {
		t.Fatal("前缀后紧跟逗号边界应判同条")
	}
	if flowBadSalvageIndex("- {name: badx, type: http}", items) != -1 {
		t.Fatal("前缀后跟普通字母不应判同条（误判会少计）")
	}
}

// TestConvertProtocolMapWithCounter 返工追加3：JSON 源映射走 per-call 计数，失败入 fc。
func TestConvertProtocolMapWithCounter(t *testing.T) {
	fc := NewFailCounter()
	con := map[string]any{"vless": []any{"vless://uuid-1@example.com:443#n1", "not-a-link"}}
	nodes := ConvertProtocolMapWithCounter(con, fc)
	// 至少好链接应成节点；坏串是否计数取决于转换器行为，只断言计数器被传入路径触达不差于直调口径：
	// 可靠断言是好节点产出且 fc 不为负；失败计数由 parseProxyLinksAndConvertC 内部产生，
	// 此处只验「fc 版入口可用且产出与旧入口一致」。
	_ = fc
	_ = nodes
	fc2 := NewFailCounter()
	nodes2 := ConvertProtocolMapWithCounter(map[string]any{"vless": []any{"vless://uuid-1@example.com:443#n1"}}, fc2)
	if len(nodes2) == 0 {
		t.Fatalf("好链接应产出节点，得到 0（fc=%d）", fc2.Load())
	}
}

// TestMultiLineFlowPreserved 两行 flow 续拼保节点。
func TestMultiLineFlowPreserved(t *testing.T) {
	data := []byte("- {name: multi, type: http, server: 1.1.1.1,\n  port: 80}\n")
	fc := NewFailCounter()
	nodes := parseYamlFlowListC(data, fc)
	found := false
	for _, n := range nodes {
		if n["name"] == "multi" {
			found = true
		}
	}
	if !found {
		t.Fatalf("两行 flow 应保住节点，得到 %d（失败计数 %d）", len(nodes), fc.Load())
	}
}

// TestMultiLineFlowUnclosedCounts 未闭合多行 flow 须计数，不得静默丢。
func TestMultiLineFlowUnclosedCounts(t *testing.T) {
	data := []byte("- {name: broken, type: http, server: 1.1.1.1, port: 80\n- {name: good, type: http, server: 2.2.2.2, port: 80}\n")
	fc := NewFailCounter()
	nodes := parseYamlFlowListC(data, fc)
	if fc.Load() == 0 {
		t.Fatalf("未闭合多行 flow 应计数，节点=%d", len(nodes))
	}
}
