package parse

import (
	"bytes"
	"log/slog"
	"unicode"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
)

// clashChunkItems 分块解析时每块包含的节点数。
//
// goccy/go-yaml 解析时要先构建整份文档的 token 与 AST，峰值内存约为原文的 100~150 倍
// （实测 4.4MB / 5 万节点的 Clash 配置，一次性 Unmarshal 峰值 500~600MB，耗时 1.6s+）。
// 按每 500 个节点一块解析，AST 随块释放，峰值只与块大小有关，与订阅总大小无关。
const clashChunkItems = 500

// clashChunkBytes 分块解析的字节预算，与 clashChunkItems 共同决定块边界。
//
// 只限条目数不够：条目很少、单条很大（或整份 50MB 而条目不超过 500）时，
// 一整块仍会被直接 Unmarshal，峰值随原文线性放大到 GB 级。
// 取 2MB（与 fullParseMaxBytes 同量级、更保守）：单块 AST 峰值约 200~300MB。
const clashChunkBytes = 2 << 20

// looksStructured 快速判断数据是否「有可能」被 YAML/JSON 解析为 map 或 list。
//
// 订阅内容大多是 base64 / 逐行链接 / ip:port 列表 / 网页，它们要么被 YAML 当作单个标量字符串，
// 要么直接报错，最终都要落到行级解析器，但 yaml.Unmarshal 仍会为它们白白构建一遍完整 AST
// （实测 5MB 文本约 100~230ms、100~150MB 峰值）。
//
// 一份 YAML/JSON 文档要解析成 map 或 list，至少需要满足以下之一（忽略注释行）：
//   - 首个有效字符是 '{' 或 '['（flow 映射 / 序列，含紧凑 JSON）
//   - 存在以 "- " 开头的行（block 序列）
//   - 存在 "key:" 形式：冒号后紧跟空白或行尾（block 映射）
//
// 一个都不满足时，yaml.Unmarshal 的结果只可能是标量或错误，可以直接跳过。
// 该判断偏保守：误判为「有结构」只会退回到原来的慢路径，不会丢数据。
func looksStructured(data []byte) bool {
	first := true
	for len(data) > 0 {
		var line []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, data = data[:i], data[i+1:]
		} else {
			line, data = data, nil
		}

		// 去掉行首空白与 UTF-8 BOM
		line = bytes.TrimLeft(line, " \t\r\xEF\xBB\xBF")
		if len(line) == 0 || line[0] == '#' {
			continue
		}

		if first {
			first = false
			if line[0] == '{' || line[0] == '[' {
				return true
			}
		}
		if line[0] == '-' && (len(line) == 1 || line[1] == ' ' || line[1] == '\t' || line[1] == '\r') {
			return true
		}
		for rest := line; ; {
			i := bytes.IndexByte(rest, ':')
			if i < 0 {
				break
			}
			if i+1 == len(rest) || rest[i+1] == ' ' || rest[i+1] == '\t' || rest[i+1] == '\r' {
				return true
			}
			rest = rest[i+1:]
		}
	}
	return false
}

// hasYamlAlias 粗略检测 YAML 别名引用（*name）。
// 别名可能跨块引用前面定义的锚点，分块解析会丢失上下文，检测到时退回整体解析。
//
// 扫描时跳过三类不可能是别名的位置，否则节点名带星必然误判（误判的后果是整份
// 订阅被当作含别名而拒绝整体解析）：
//   - 双引号标量（支持 \" 转义）与单引号标量（支持 ” 转义）内部；
//   - # 注释（# 前是空白或行首时视为注释起始，此后整行跳过）。
//
// 引号仅在词元边界（行首或空白/[/{/,:/- 之后）才进入引号态，普通单词内部的
// 撇号（如 it's）不算引号起始。
//
// 别名必须出现在「节点起始」位置：'*' 之前最近的非空白字符是 [ { , 或行首，
// 或 ':'/'-' 且它们真的是节点起始分隔符（后跟空白/行尾/流指示符，或流式映射的
// 键分隔符），或前一个词元以 &（锚）/!（标签）开头。普通标量中段的星
// （如 name: a*b、password: a:*b、节点名含 " *"）不误判。
//
// 首字符判据保守口径：'*' 后不是空白、不是 []{}#, 分隔符、也不是 goccy 必然
// 报错的标点（! @ % |，如 &!x 这类锚点 goccy 直接报错、无从构造炸弹）时，
// 一律疑似别名。探针证实 &.a /*！ 这类标点锚点 goccy 同样展开，
// 只认字母/数字/下划线/连字符会漏掉这类锚点炸弹。
func hasYamlAlias(data []byte) bool {
	boundary := func(i int) bool {
		if i == 0 {
			return true
		}
		switch data[i-1] {
		case ' ', '\t', '\n', '\r', '[', '{', ',', ':', '-':
			return true
		}
		return false
	}
	as := newAliasScan()
	inDouble, inSingle, inComment := false, false, false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inComment {
			if c == '\n' {
				inComment = false
			}
			continue
		}
		if inDouble {
			switch c {
			case '\\':
				i++
			case '"':
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(data) && data[i+1] == '\'' {
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		switch c {
		case '#':
			if i == 0 || data[i-1] == ' ' || data[i-1] == '\t' || data[i-1] == '\n' || data[i-1] == '\r' {
				inComment = true
			}
		case '"':
			if boundary(i) {
				inDouble = true
			}
		case '\'':
			if boundary(i) {
				inSingle = true
			}
		case '*':
			if i+1 >= len(data) {
				return false
			}
			next, _ := utf8.DecodeRune(data[i+1:])
			if unicode.IsSpace(next) {
				continue
			}
			switch next {
			case '[', ']', '{', '}', ',', '#', '!', '@', '%', '|':
				continue
			}
			if as.atNodeStart(data, i) {
				return true
			}
		}
	}
	return false
}

// aliasScan 是「是否处于节点起始」判定的前向单遍状态机。
//
// 旧实现每个 '*' 都向左回扫到行首，单行长文本整体是 O(n²)。
// 这里维护以下状态，使每字节只被消费一次：
//   - lastSep：最近一次出现的分隔符下标；
//   - lastNonSpaceTab：最近一个非空格/Tab 字节下标（对应旧实现的 j）；
//   - tokenFirst：当前词元首字符；
//   - lastNonSpaceTokenFirst / lastNonSpaceHasSep：在 lastNonSpaceTab 被记录的那一刻，
//     包含它的词元首字符与它之前是否有分隔符（对应旧实现 TrimSpace 后的首字符与回扫结果）。
//
// 语义与旧回扫实现逐字节等价，由属性测试对照保证。
// aliasFlowFrame 是流式集合栈的一层。
type aliasFlowFrame struct {
	open    byte // 开符号：'{' 或 '['
	inValue bool // 流式映射的当前条目已越过键分隔符
}

type aliasScan struct {
	pos                    int  // 已消费到的字节下标
	lastSep                int  // 最近分隔符下标，-1 表示尚无
	lastNonSpaceTab        int  // 最近非空格/Tab 字节下标，-1 表示尚无
	tokenFirst             byte // 当前词元首字符，0 表示尚未出现
	spaceUntil             int  // 已判定为空白 rune 的结束位置，其续字节不再参与首字符判定
	lastNonSpaceTokenFirst byte // 包含 lastNonSpaceTab 的词元首字符
	lastNonSpaceHasSep     bool // lastNonSpaceTab 之前是否已有分隔符
	lastNonSpaceSepOK      bool // lastNonSpaceTab 处的 ':'/'-' 是否算节点起始分隔符
	flow                   []aliasFlowFrame
}

func newAliasScan() *aliasScan {
	return &aliasScan{lastSep: -1, lastNonSpaceTab: -1}
}

// step 消费 data[i] 并推进状态。
func (s *aliasScan) step(data []byte, i int) {
	c := data[i]
	sepOK := true
	switch c {
	case ' ', '\t', '\n', '\r', '[', '{', ',', ':', '-':
		s.lastSep = i
		s.tokenFirst = 0
		s.spaceUntil = 0
		if c == ':' || c == '-' {
			sepOK = s.sepFollowed(data, i)
		}
	default:
		// 与 bytes.TrimSpace 同口径：首个非空白 rune 才算词元首字符，
		// 空白 rune 的续字节（如 NBSP 的第二字节）不能抢占首字符。
		if s.tokenFirst == 0 && i >= s.spaceUntil {
			r, size := utf8.DecodeRune(data[i:])
			if unicode.IsSpace(r) {
				s.spaceUntil = i + size
			} else {
				s.tokenFirst = c
			}
		}
	}
	// 流式集合栈：开符号入栈、匹配的闭合出栈、',' 重置当前条目、
	// ':' 把当前流式映射推进到值位置。
	switch c {
	case '{', '[':
		s.flow = append(s.flow, aliasFlowFrame{open: c})
	case '}':
		if n := len(s.flow); n > 0 && s.flow[n-1].open == '{' {
			s.flow = s.flow[:n-1]
		}
	case ']':
		if n := len(s.flow); n > 0 && s.flow[n-1].open == '[' {
			s.flow = s.flow[:n-1]
		}
	case ',':
		if n := len(s.flow); n > 0 {
			s.flow[n-1].inValue = false
		}
	case ':':
		if n := len(s.flow); n > 0 && s.flow[n-1].open == '{' {
			s.flow[n-1].inValue = true
		}
	}
	if c != ' ' && c != '\t' {
		s.lastNonSpaceTab = i
		s.lastNonSpaceTokenFirst = s.tokenFirst
		s.lastNonSpaceHasSep = s.lastSep >= 0
		s.lastNonSpaceSepOK = sepOK
	}
}

// sepFollowed 判断 i 处的 ':'/'-' 是否算「节点起始分隔符」。
//
// ':' 在流式映射的键位置（最内层是 '{' 且当前条目尚未进入值位置）时，
// 即便紧邻后续字节也是键分隔符：goccy 实测 {d:*x}、{"d":*x} 会展开成别名，
// 而 {name: HK:*1}、{d:a:*b}、[d:*x] 不会（后三者 ':' 处于值位置或流式序列中）。
// 其余情况要求后面是空白、行尾或流指示符，即 YAML 的 "': '" / "'- '" 形态；
// 普通标量里的 a:*b、a-*b 不是分隔符。
func (s *aliasScan) sepFollowed(data []byte, i int) bool {
	if data[i] == ':' {
		if n := len(s.flow); n > 0 && s.flow[n-1].open == '{' && !s.flow[n-1].inValue {
			return true
		}
	}
	if i+1 >= len(data) {
		return true
	}
	switch data[i+1] {
	case ' ', '\t', '\n', '\r', '[', ']', '{', '}', ',':
		return true
	}
	return false
}

// atNodeStart 判断 p 处（'*' 位置）是否处于节点起始；p 必须单调不减。
func (s *aliasScan) atNodeStart(data []byte, p int) bool {
	for ; s.pos < p; s.pos++ {
		s.step(data, s.pos)
	}
	if s.lastNonSpaceTab < 0 {
		return true
	}
	switch data[s.lastNonSpaceTab] {
	case '\n', '\r', '[', '{', ',':
		return true
	case ':', '-':
		// 只有真正的节点起始分隔符才算：普通标量里的 a:*b、a-*b 不是别名。
		return s.lastNonSpaceSepOK
	}
	// 前一个词元以 & 或 ! 开头（锚定/打标签的别名节点）；
	// 没有任何分隔符时旧实现返回 false（整段就是一个词元）。
	if !s.lastNonSpaceHasSep {
		return false
	}
	return s.lastNonSpaceTokenFirst == '&' || s.lastNonSpaceTokenFirst == '!'
}

// indentOf 返回行首空格数；行首出现 Tab 时返回 -1（YAML 不允许 Tab 缩进，交给整体解析去报错/容错）。
func indentOf(line []byte) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	if n < len(line) && line[n] == '\t' {
		return -1
	}
	return n
}

// isBlankOrComment 判断是否为空行或注释行。
func isBlankOrComment(line []byte) bool {
	t := bytes.TrimSpace(line)
	return len(t) == 0 || t[0] == '#'
}

// yamlSeqMode 指定 streamYamlSeq 处理哪种形态的列表。
type yamlSeqMode int

const (
	// seqClashProxies 顶层 proxies: 键下的列表（标准 Clash/Mihomo 配置）
	seqClashProxies yamlSeqMode = iota
	// seqRootList 整份文档就是一个根级列表（- {name: …} 逐行写法），元素为映射
	seqRootList
)

// streamClashProxies 分块流式解析标准 Clash/Mihomo 配置，见 streamYamlSeq。
func streamClashProxies(data []byte, yield func(map[string]any) bool, failCount ...*int) bool {
	return streamYamlSeq(data, seqClashProxies, yield, failCount...)
}

// streamRootList 分块流式解析「整份文档是一个节点映射列表」的订阅，见 streamYamlSeq。
// 元素按 ConvertGeneralJSONArray 的规则转换（兼容旧式 Shadowsocks 导出等）。
func streamRootList(data []byte, yield func(map[string]any) bool, failCount ...*int) bool {
	return streamYamlSeq(data, seqRootList, yield, failCount...)
}

func addFail(failCount []*int, n int) {
	for _, p := range failCount {
		if p != nil {
			*p += n
		}
	}
}

// streamYamlSeq 对形如
//
//	proxies:
//	  - {name: a, type: ss, ...}
//	  - name: b
//	    type: vmess
//
// （seqClashProxies）或根级列表
//
//   - {name: a, type: ss, ...}
//   - {name: b, type: vmess, ...}
//
// （seqRootList）的订阅，按 clashChunkItems 个节点一块地逐块解析，通过 yield 逐个产出节点。
//
// 返回 handled=true 表示已经处理完毕（至少产出一个节点，或 yield 要求中止），
// 调用方不应再走其它解析路径；返回 false 表示本函数不适用或没有解析出任何节点，
// 此时一个节点都没有产出，调用方应退回原有的整体解析逻辑，行为与改动前一致。
//
// 不适用的情形（均退回整体解析）：多文档（---）、含 YAML 别名、存在多个顶层 proxies 键、
// proxies 写成单行 flow（proxies: [...]）、块内出现 Tab 缩进、块为空；
// seqRootList 还要求整份文档只有这一个列表，且第一项是映射（字符串列表走链接解析路径）。
//
// 与整体解析相比，另有一处刻意的差异：某个节点（或某一块）语法损坏时，只丢弃损坏的部分；
// 原先整份配置会解析失败，转而依赖后面的行级容错解析器，而容错解析器同样是「一处出错全部作废」。
func streamYamlSeq(data []byte, mode yamlSeqMode, yield func(map[string]any) bool, failCount ...*int) (handled bool) {
	root := mode == seqRootList
	if !root && !bytes.Contains(data, []byte("proxies:")) {
		return false
	}
	if bytes.Contains(data, []byte("\n---")) || hasYamlAlias(data) {
		return false
	}

	// ── 第 1 遍：只扫描行边界，定位列表并记录每个列表项的起始偏移（不解析、不拷贝）
	var (
		inBlock        = root // 根级列表从文档开头就在「块」内
		blockEnd       = len(data)
		lastContentEnd int // 块内最后一条非空非注释行的结束偏移
		itemIndent     = -1
		starts         []int
	)

	for pos := 0; pos < len(data); {
		end := bytes.IndexByte(data[pos:], '\n')
		next := len(data)
		line := data[pos:]
		if end >= 0 {
			line = data[pos : pos+end]
			next = pos + end + 1
		}

		if !inBlock {
			// 寻找顶层 proxies: 键
			if bytes.HasPrefix(line, []byte("proxies:")) {
				rest := bytes.TrimSpace(line[len("proxies:"):])
				if len(rest) > 0 && rest[0] != '#' {
					return false // proxies: [...] 等单行写法
				}
				inBlock = true
			}
			pos = next
			continue
		}

		// 已进入列表块
		if !root && bytes.HasPrefix(line, []byte("proxies:")) {
			return false // 多个顶层 proxies 键，交给原有逻辑
		}
		if blockEnd != len(data) {
			// 块已结束，继续往后只为检查是否还有第二个 proxies 键
			pos = next
			continue
		}
		if isBlankOrComment(line) {
			pos = next
			continue
		}

		ind := indentOf(line)
		if ind < 0 {
			return false
		}
		t := bytes.TrimLeft(line, " ")
		isItem := t[0] == '-' && (len(t) == 1 || t[1] == ' ' || t[1] == '\t' || t[1] == '\r')

		if itemIndent < 0 {
			if !isItem {
				return false // 列表位置上不是列表（空块、映射等）
			}
			itemIndent = ind
		}

		switch {
		case ind < itemIndent, ind == itemIndent && !isItem:
			if root {
				return false // 根级列表之后还有别的内容，不是单纯的列表
			}
			blockEnd = pos // 遇到下一个顶层键（如 proxy-groups:），块结束
		case ind == itemIndent && isItem:
			starts = append(starts, pos)
		}
		if blockEnd == len(data) {
			lastContentEnd = next
		}
		pos = next
	}

	if !inBlock || len(starts) == 0 {
		return false
	}
	// 末条跨度以条目自身的结束位置为准：尾部空行与注释不属于任何条目，
	// 若计入最后一条，尾部注释超过字节预算时会把合法末条判成损坏丢弃。
	if lastContentEnd > 0 {
		blockEnd = lastContentEnd
	}

	// ── 第 2 遍：按块解析
	type seqDoc struct {
		Proxies []any `yaml:"proxies"`
	}
	buf := make([]byte, 0, 64<<10)

	// parseRange 解析 data[from:to]（由若干完整列表项组成）；成功返回 true
	parseRange := func(from, to int) ([]any, bool) {
		buf = append(buf[:0], "proxies:\n"...)
		buf = append(buf, data[from:to]...)
		var doc seqDoc
		if err := yaml.Unmarshal(buf, &doc); err != nil {
			return nil, false
		}
		return doc.Proxies, true
	}

	// 根级列表：第一项必须是映射，否则交给字符串列表等其它路径
	if root {
		to := blockEnd
		if len(starts) > 1 {
			to = starts[1]
		}
		if to-starts[0] > clashChunkBytes {
			// 首项超过字节预算：不解析，按不适用退回其它路径（整份解析另有 8MB 上限）。
			return false
		}
		first, ok := parseRange(starts[0], to)
		if !ok || len(first) != 1 {
			return false
		}
		if _, isMap := first[0].(map[string]any); !isMap {
			return false
		}
	}

	var (
		stopped bool
		total   int
	)
	emit := func(list []any) {
		if root {
			for _, n := range ConvertGeneralJSONArray(list) {
				total++
				if !yield(n) {
					stopped = true
					return
				}
			}
			return
		}
		for i, v := range list {
			list[i] = nil
			n, ok := v.(map[string]any)
			if !ok {
				continue
			}
			total++
			if !yield(n) {
				stopped = true
				return
			}
		}
	}

	ranges := chunkItemRanges(starts, blockEnd, clashChunkItems, clashChunkBytes)
	for _, rg := range ranges {
		if stopped {
			break
		}
		ci, cj := rg[0], rg[1]
		from := starts[ci]
		to := blockEnd
		if cj < len(starts) {
			to = starts[cj]
		}
		// 单条目自身超过字节预算：无法安全解析，按损坏计数跳过。
		if to-from > clashChunkBytes {
			addFail(failCount, 1)
			slog.Debug("YAML 分块解析：单条超过字节预算，按损坏丢弃", "bytes", to-from)
			continue
		}

		if list, ok := parseRange(from, to); ok {
			emit(list)
			continue
		}

		// 本块有损坏的节点：逐项重试，隔离坏项，保住同块的其它节点
		bad := 0
		for k := ci; k < cj && !stopped; k++ {
			s, e := starts[k], to
			if k+1 < cj {
				e = starts[k+1]
			}
			if list, ok := parseRange(s, e); ok {
				emit(list)
			} else {
				bad++
			}
		}
		addFail(failCount, bad)
		slog.Debug("YAML 分块解析：丢弃损坏的节点", "数量", bad)
	}

	if total > 0 || stopped {
		slog.Debug("YAML 分块解析完成", "节点", total, "块数", len(ranges))
		return true
	}
	return false
}

// chunkItemRanges 把条目下标按「条目数 ∧ 字节预算」切成区间 [i,j)。
// 区间覆盖全部条目、顺序连续；跨多条目的区间总字节不超过 maxBytes。
// 单条目自身超过 maxBytes 时独占一个区间，由调用方按损坏计数丢弃
// （这里不跳过，保住「是否停止由调用方 yield 决定」的语义）。
func chunkItemRanges(starts []int, blockEnd, maxItems, maxBytes int) [][2]int {
	itemEnd := func(k int) int {
		if k+1 < len(starts) {
			return starts[k+1]
		}
		return blockEnd
	}
	var ranges [][2]int
	for i := 0; i < len(starts); {
		j := i + 1
		size := itemEnd(i) - starts[i]
		if size <= maxBytes {
			for j < len(starts) && j-i < maxItems {
				sz := itemEnd(j) - starts[j]
				if size+sz > maxBytes {
					break
				}
				size += sz
				j++
			}
		}
		ranges = append(ranges, [2]int{i, j})
		i = j
	}
	return ranges
}
