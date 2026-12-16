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
