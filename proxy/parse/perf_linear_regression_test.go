package parse

// 本文件回归四条平方级缺陷（PP-1 ~ PP-4）。断言均不依赖具体机器速度：
// 要么用「数量级的超时余量」（旧实现是平方级，新实现线性），
// 要么断言旧实现根本不具备的字节预算行为。

import (
	"bytes"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// runWithin 要求 f 在 d 内返回，超时即失败。
// 只用于「旧实现平方级、新实现线性」的对照：两个数量级的差距，
// 不依赖具体机器速度。f 内不得调用 t（超时后测试已结束）。
func runWithin(t *testing.T, d time.Duration, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s 未在 %v 内完成（旧实现为平方级，此断言在旧代码上必红）", what, d)
	}
}

// PP-1：atNodeStart 对每个 '*' 向左回扫到行首，单行长文本是 O(n²)。
// 1MB 单行约 51 万个 '*'，旧实现约 1.3e11 次字节比较。
func TestHasYamlAliasLinearOnLongLine(t *testing.T) {
	data := []byte(strings.Repeat("a*", 512<<10))
	var got bool
	runWithin(t, 10*time.Second, "hasYamlAlias 扫描 1MB 单行", func() {
		got = hasYamlAlias(data)
	})
	if got {
		t.Fatal("普通标量中段的星号不应判为别名")
	}
}

// PP-2：每续一行都对整个 pending 重扫，O(L²)。
// 3 万行、约 2.9MB 的未闭合 flow，旧实现约 4e10 次字节扫描。
func TestFlowPendingScanLinear(t *testing.T) {
	var b strings.Builder
	b.WriteString("- {name: multi, type: http, server: 1.1.1.1, pad: \"\n")
	for i := 0; i < 30000; i++ {
		b.WriteString(strings.Repeat("a", 96))
		b.WriteString("\n")
	}
	b.WriteString("\", port: 80}\n")
	data := []byte(b.String())
	runWithin(t, 10*time.Second, "多行 flow 续拼 2.9MB", func() {
		parseYamlFlowListC(data, NewFailCounter())
	})
}

// PP-2：pending 无字节上限。约 4.5MB 的未闭合 flow 应被丢弃并计 1 次失败。
// 旧实现无上限：它会把整条拼完并成功解析出 1 个节点、失败数为 0。
func TestFlowPendingByteCap(t *testing.T) {
	pad := strings.Repeat("a", 1500*1024)
	data := []byte("- {name: big, type: http, server: 1.1.1.1, port: 80, pad: \"" +
		pad + "\n" + pad + "\n" + pad + "\"}\n")
	fc := NewFailCounter()
	nodes := parseYamlFlowListC(data, fc)
	if len(nodes) != 0 {
		t.Fatalf("超过 pending 字节上限的条目应被丢弃，得到 %d 个节点（旧实现无上限）", len(nodes))
	}
	if fc.Load() != 1 {
		t.Fatalf("超限丢弃应计 1 次失败，得到 %d", fc.Load())
	}
}

// PP-3：分块只有条目数上限，没有字节预算。单条 3MB 的合法节点
// 在「条目 ≤ 500」时会被整块 Unmarshal；应改为按损坏计数跳过。
func TestStreamClashProxiesSkipsOversizeItem(t *testing.T) {
	huge := strings.Repeat("x", 3<<20)
	var b strings.Builder
	b.WriteString("proxies:\n")
	b.WriteString("  - {name: small0, type: http, server: 1.1.1.1, port: 80}\n")
	fmt.Fprintf(&b, "  - {name: huge, type: http, server: 2.2.2.2, port: 80, pad: \"%s\"}\n", huge)
	b.WriteString("  - {name: small1, type: http, server: 3.3.3.3, port: 80}\n")

	var names []string
	fail := 0
	ok := streamClashProxies([]byte(b.String()), func(m map[string]any) bool {
		names = append(names, fmt.Sprint(m["name"]))
		return true
	}, &fail)
	if !ok {
		t.Fatal("应处理该配置")
	}
	if fail != 1 {
		t.Fatalf("超预算条目应按损坏计 1，得到 %d（旧实现无字节预算，恒为 0）", fail)
	}
	if len(names) != 2 || names[0] != "small0" || names[1] != "small1" {
		t.Fatalf("只应保留两条小节点，得到 %v", names)
	}
}

// PP-3：根级首项校验同样要走字节预算。首项 3MB 时不解析它，退回其它路径。
func TestStreamRootListOversizeFirstItemFallsBack(t *testing.T) {
	huge := strings.Repeat("x", 3<<20)
	data := []byte(fmt.Sprintf("- {name: huge, type: http, server: 1.1.1.1, port: 80, pad: \"%s\"}\n- {name: b, type: http, server: 2.2.2.2, port: 80}\n", huge))
	if streamRootList(data, func(map[string]any) bool { return true }) {
		t.Fatal("首项超过字节预算时不应由分块路径处理（旧实现会解析并返回 true）")
	}
}

// PP-4：每条坏行都遍历全部 salvage 条目并逐条规范化，O(坏行×条目×长度)。
// 6000 坏行 + 6000 好条目，旧实现约 4e9 次字符处理。
func TestSalvageFlowBadIndexLinear(t *testing.T) {
	var b strings.Builder
	b.WriteString("proxies:\n")
	for i := 0; i < 6000; i++ {
		fmt.Fprintf(&b, "  - {name: bad%d, server: [unclosed}\n", i)
	}
	for i := 0; i < 6000; i++ {
		fmt.Fprintf(&b, "  - {name: good%d, type: http, server: 1.1.1.1, port: 80}\n", i)
	}
	data := []byte(b.String())
	runWithin(t, 10*time.Second, "salvage/flow 败集对账 1.2 万条目", func() {
		extractAndParseProxiesC(data, NewFailCounter())
	})
}

// legacyAtNodeStart 是 PP-1 修复前的回扫实现，保留作属性测试的对照。
// 现已同步流式上下文语义：':'/'-' 只有真正构成节点起始分隔符时才算数。
func legacyAtNodeStart(data []byte, p int) bool {
	j := p - 1
	for j >= 0 && (data[j] == ' ' || data[j] == '\t') {
		j--
	}
	if j < 0 {
		return true
	}
	switch data[j] {
	case '\n', '\r', '[', '{', ',':
		return true
	case ':', '-':
		return legacySepAt(data, j)
	}
	for j >= 0 {
		switch data[j] {
		case ' ', '\t', '\n', '\r', '[', '{', ',', ':', '-':
			c := data[j+1 : p]
			c = bytes.TrimSpace(c)
			return len(c) > 0 && (c[0] == '&' || c[0] == '!')
		}
		j--
	}
	return false
}

// legacyFlowFrame 是流式集合栈的参考实现版本。
type legacyFlowFrame struct {
	open    byte
	inValue bool
}

// legacySepAt 是 aliasScan.sepFollowed 的直白参考实现：判断 j 处的 ':'/'-'
// 是否算节点起始分隔符。流式上下文由从头重放得到，参考实现允许 O(n²)。
func legacySepAt(data []byte, j int) bool {
	if data[j] == ':' {
		var stack []legacyFlowFrame
		for i := 0; i < j; i++ {
			switch data[i] {
			case '{':
				stack = append(stack, legacyFlowFrame{open: '{'})
			case '[':
				stack = append(stack, legacyFlowFrame{open: '['})
			case '}':
				if n := len(stack); n > 0 && stack[n-1].open == '{' {
					stack = stack[:n-1]
				}
			case ']':
				if n := len(stack); n > 0 && stack[n-1].open == '[' {
					stack = stack[:n-1]
				}
			case ',':
				if n := len(stack); n > 0 {
					stack[n-1].inValue = false
				}
			case ':':
				if n := len(stack); n > 0 && stack[n-1].open == '{' {
					stack[n-1].inValue = true
				}
			}
		}
		if n := len(stack); n > 0 && stack[n-1].open == '{' && !stack[n-1].inValue {
			return true
		}
	}
	if j+1 >= len(data) {
		return true
	}
	switch data[j+1] {
	case ' ', '\t', '\n', '\r', '[', ']', '{', '}', ',':
		return true
	}
	return false
}

// legacyFlowBadSalvageIndex 是 PP-4 修复前的线性查找实现，保留作属性测试的对照。
func legacyFlowBadSalvageIndex(flowText string, salvageItems [][]string) int {
	t := normalizeFlowIdentity(flowText)
	if t == "" {
		return -1
	}
	for i, item := range salvageItems {
		joined := make([]string, 0, len(item))
		for _, ln := range item {
			if s := strings.TrimSpace(ln); s != "" {
				joined = append(joined, s)
			}
		}
		if j := normalizeFlowIdentity(strings.Join(joined, " ")); j != "" {
			if j == t || sameFlowItemByPrefix(j, t) {
				return i
			}
		}
		for _, ln := range item {
			s := normalizeFlowIdentity(ln)
			if s == "" {
				continue
			}
			if s == t {
				return i
			}
			if sameFlowItemByPrefix(s, t) {
				return i
			}
		}
	}
	return -1
}

// TestAliasScanMatchesLegacyAtNodeStart：前向单遍状态机与旧回扫实现逐位置等价。
func TestAliasScanMatchesLegacyAtNodeStart(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	alphabet := []string{" ", "\t", "\n", "\r", ":", "-", "[", "{", "}", "]", ",", "&", "!", "*", "a", "b", "\"", "'", "#", "é", "\v", "\u00a0"}
	for iter := 0; iter < 300; iter++ {
		var b strings.Builder
		for n := rng.Intn(120); n > 0; n-- {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		data := []byte(b.String())
		as := newAliasScan()
		for p := 0; p <= len(data); p++ {
			got := as.atNodeStart(data, p)
			want := legacyAtNodeStart(data, p)
			if got != want {
				t.Fatalf("p=%d got=%v want=%v data=%q", p, got, want, data)
			}
		}
	}
}

// TestSalvageIdentityIndexMatchesLegacy：身份索引查表与旧线性查找返回同一下标。
func TestSalvageIdentityIndexMatchesLegacy(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	pieces := []string{" ", "a", "b", ",", "}", "]", "{", ":", "\"", "'", "x", "-"}
	randText := func(max int) string {
		var b strings.Builder
		for n := rng.Intn(max + 1); n > 0; n-- {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		return b.String()
	}
	for iter := 0; iter < 300; iter++ {
		items := make([][]string, rng.Intn(6)+1)
		for i := range items {
			for l := rng.Intn(3) + 1; l > 0; l-- {
				items[i] = append(items[i], randText(12))
			}
		}
		idx := newSalvageIdentityIndex(items)
		for k := 0; k < 20; k++ {
			var bad string
			switch rng.Intn(4) {
			case 0:
				bad = randText(14)
			case 1:
				bad = strings.Join(items[rng.Intn(len(items))], " ")
			case 2:
				it := items[rng.Intn(len(items))]
				bad = it[rng.Intn(len(it))]
			case 3:
				s := strings.Join(items[rng.Intn(len(items))], " ")
				if len(s) > 1 {
					bad = s[:rng.Intn(len(s))]
				}
			}
			got := idx.lookup(bad)
			want := legacyFlowBadSalvageIndex(bad, items)
			if got != want {
				t.Fatalf("bad=%q items=%q got=%d want=%d", bad, items, got, want)
			}
		}
	}
}

// TestChunkItemRangesBudget：分块区间覆盖完整、顺序连续，多条目区间不超字节预算。
func TestChunkItemRangesBudget(t *testing.T) {
	starts := []int{0, 100, 200, 3000, 4000}
	blockEnd := 4100
	ranges := chunkItemRanges(starts, blockEnd, 500, 1000)
	want := [][2]int{{0, 2}, {2, 3}, {3, 4}, {4, 5}}
	if len(ranges) != len(want) {
		t.Fatalf("区间数应为 %d，得到 %v", len(want), ranges)
	}
	for i := range want {
		if ranges[i] != want[i] {
			t.Fatalf("第 %d 个区间应为 %v，得到 %v（全部 %v）", i, want[i], ranges[i], ranges)
		}
	}
	prev := 0
	for _, r := range ranges {
		if r[0] != prev || r[1] <= r[0] {
			t.Fatalf("区间须顺序连续且非空: %v（prev=%d）", ranges, prev)
		}
		prev = r[1]
		if r[1]-r[0] > 1 {
			to := blockEnd
			if r[1] < len(starts) {
				to = starts[r[1]]
			}
			if to-starts[r[0]] > 1000 {
				t.Fatalf("多条目区间超过字节预算: %v = %d 字节", r, to-starts[r[0]])
			}
		}
	}
	if prev != len(starts) {
		t.Fatalf("区间应覆盖全部条目，覆盖到 %d / %d", prev, len(starts))
	}

	// 条目数上限：10 个短条目、每次最多 3 个 → 3,3,3,1
	var st []int
	for i := 0; i < 10; i++ {
		st = append(st, i*10)
	}
	got := chunkItemRanges(st, 100, 3, 1<<20)
	wantCounts := []int{3, 3, 3, 1}
	if len(got) != len(wantCounts) {
		t.Fatalf("条目数上限应切 4 块，得到 %v", got)
	}
	for i, wc := range wantCounts {
		if got[i][1]-got[i][0] != wc {
			t.Fatalf("第 %d 块应有 %d 条，得到 %v", i, wc, got[i])
		}
	}
}

// PP-4 残留：register/lookup 对每个边界字符都从文本开头重扫引号状态，
// 单行最坏仍是 O(L²)。1MB 全逗号单行约 100 万次边界命中、平均 0.5MB 扫描。
func TestSalvageIdentityIndexLinearOnLongBoundaryLine(t *testing.T) {
	line := strings.Repeat(",", 1<<20)
	runWithin(t, 10*time.Second, "salvage 身份索引 1MB 全逗号单行", func() {
		idx := newSalvageIdentityIndex([][]string{{line}})
		_ = idx.lookup(line)
	})
}

// PP-3 残留：尾部空行/注释被算进最后一条的跨度。尾部注释超过 2MB 字节预算时，
// 最后一条合法小节点会被判超预算并计损坏丢弃。
func TestStreamLastItemIgnoresTrailingComments(t *testing.T) {
	item := "  - {name: small, type: http, server: 1.1.1.1, port: 80}\n"
	comments := "# " + strings.Repeat("x", 3<<20) + "\n"
	cases := []struct{ name, data string }{
		{"文件尾", "proxies:\n" + item + comments},
		{"下一个顶层键前", "proxies:\n" + item + comments + "proxy-groups:\n  - name: g\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var names []string
			fail := 0
			ok := streamClashProxies([]byte(tc.data), func(m map[string]any) bool {
				names = append(names, fmt.Sprint(m["name"]))
				return true
			}, &fail)
			if !ok {
				t.Fatal("应处理该配置（最后一条是合法小节点）")
			}
			if fail != 0 {
				t.Fatalf("尾部注释不应计入末条预算，失败数应为 0，得到 %d", fail)
			}
			if len(names) != 1 || names[0] != "small" {
				t.Fatalf("应保留一条小节点，得到 %v", names)
			}
		})
	}
}

// TestFlowQuoteScanMatchesByteInsideQuote：前向引号状态机在边界字符位置上的结论
// 必须与逐位置回扫的 byteInsideQuote 一致（属性对照随机数据）。
func TestFlowQuoteScanMatchesByteInsideQuote(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	pieces := []string{" ", "a", ",", "}", "]", "{", ":", "\"", "'", "\\", "x"}
	for iter := 0; iter < 3000; iter++ {
		var b strings.Builder
		for n := rng.Intn(40); n > 0; n-- {
			b.WriteString(pieces[rng.Intn(len(pieces))])
		}
		s := b.String()
		var q flowQuoteScan
		for k := 0; k < len(s); k++ {
			// 旧实现从 k=1 开始登记前缀，k=0 不参与比较。
			if k > 0 {
				switch s[k] {
				case ',', '}', ']':
					got := q.boundaryAt(s, k)
					want := !byteInsideQuote(s, k)
					if got != want {
						t.Fatalf("k=%d s=%q got=%v want=%v", k, s, got, want)
					}
				}
			}
			q.step(s, k)
		}
	}
}
