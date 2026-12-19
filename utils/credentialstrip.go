package utils

import (
	"net/url"
	"strings"
)

// IsCredentialQueryKey 判断查询键名是否凭据键。
// 覆盖 token/api_key/apikey/key/secret/password 六键（仅 URL query 语境调用），
// 先做百分号解码再大小写不敏感比对：%74oken=secret 与 ?Token= 同样命中。
// 注意：本函数只判 query 键名，节点字段本身的 password（如 - password: x）
// 不经此路径，不受影响。
func IsCredentialQueryKey(k string) bool {
	dec, err := url.PathUnescape(k)
	if err != nil {
		dec = k
	}
	// 片段路径形态（#/token=）允许键名前导 '/'，匹配前先剥掉。
	dec = strings.TrimLeft(dec, "/")
	for _, want := range []string{"token", "api_key", "apikey", "key", "secret", "password"} {
		if strings.EqualFold(dec, want) {
			return true
		}
	}
	return false
}

// StripCredentialQueryParams 删除文本中所有凭据查询参数，
// 键名先百分号解码再与六键大小写不敏感比对，
// 保证 ?%74oken=、?Token=、?API_KEY=、?secret= 等编码/变体形态一并剥掉。
// # 之后的片段同样按 ?/& 凭据键扫描：#token=x、?a=1#token=x 一并剥除，
// 而 #mtf 这类非凭据片段（订阅名）逐字保留。
func StripCredentialQueryParams(content string) (string, bool) {
	out := stripCredentialParamsOnce(content)
	return out, out != content
}

func stripCredentialParamsOnce(content string) string {
	var b strings.Builder
	b.Grow(len(content))
	i := 0
	// droppedFirst 记录「问号后的首参已被剥掉」：下一个非凭据参数
	// 的分隔符要改写成 '?'，否则留 ?& 或悬空分隔符；若后面全是凭据则不补。
	// droppedFirstFragment 同理：'#' 后的首参被剥掉时，下一个片段参数
	// 的分隔符改回 '#'，保持片段入口可见。
	droppedFirst := false
	droppedFirstFragment := false
	inQuery := false
	inFragment := false
	// seenScheme 记录「当前文本段内已出现 ://」。& 与 # 只有在此之后
	// （或已处于 query/fragment）才是参数分隔符：否则 `password: ab&token=cd`、
	// `name: foo#token=bar` 这类普通 YAML 字段会在 &/# 处被误截断。
	// 与 inQuery/inFragment 同寿命：空白或引号结束当前 URL 语境即清零。
	seenScheme := false
	// tokenStartsWithSlash 记录「当前词（空白/引号/冒号分隔）是否以 '/' 开头」。
	// '?' 只有在 URL 语境（已见 ://、已在 query/fragment）或词以 '/' 开头时
	// 才是参数入口：相对 URL /group/a/all.yaml?token=x 没有 scheme，靠前导 '/'
	// 识别；而 password: p/a?token=x 的词是 'p/a'，并非以 '/' 开头，
	// '?' 属于 password 值本身，不能据此把后面当 query 剥掉。
	// 只要求「词里出现过 '/'」会把节点密码从 '?' 处截断。
	// 已知降级（P3）：没有 scheme 也没有前导 '/' 的形态
	// （如 example.com?token=x、裸 ?token=x）不再剥，当前订阅来源
	// 只有 http(s) 绝对地址与 /group/... 相对地址，不产生这种输入；
	// '#' 同理不开启片段态，#token 在相对地址里保持原样。
	tokenStartsWithSlash := false
	// atTokenStart 标记下一个写出的字节是否是当前词的首字节。
	atTokenStart := true
	// flowDepth 记录 YAML flow 结构（{ [）的嵌套深度。值扫描只在 flow 内
	// 把 , } ] 当结束符：块级标量的逗号是值本身（?token=a,b 整段都是凭据），
	// flow 内才可能是结构分隔符。
	flowDepth := 0
	for i < len(content) {
		c := content[i]
		urlCtx := seenScheme || inQuery || inFragment
		isSep := false
		switch c {
		case '?':
			if urlCtx || tokenStartsWithSlash {
				isSep = true
				inQuery = true
				inFragment = false
			}
		case '&', '#':
			isSep = urlCtx
			if c == '#' && isSep {
				inFragment = true
				inQuery = false
			}
		case ';':
			isSep = inQuery || inFragment
		}
		if !isSep {
			b.WriteByte(c)
			if c == ':' && i+2 < len(content) && content[i+1] == '/' && content[i+2] == '/' {
				seenScheme = true
			}
			// 词首的 '/' 才是 URL 路径开头；词中间的 '/'（如密码 p/a）不构成
			// URL 语境。冒号是 YAML/JSON 键值分隔，也视为词边界。
			if atTokenStart && c == '/' {
				tokenStartsWithSlash = true
			}
			if c == ':' {
				atTokenStart = true
			} else if !isSpaceByte(c) && c != '"' && c != '\'' {
				atTokenStart = false
			}
			switch c {
			case '{', '[':
				flowDepth++
			case '}', ']':
				if flowDepth > 0 {
					flowDepth--
				}
			}
			// 空白或引号结束当前 URL 语境，避免分号/分隔符语义跨行、跨字段串到后文。
			if isSpaceByte(c) || c == '"' || c == '\'' {
				inQuery = false
				inFragment = false
				seenScheme = false
				tokenStartsWithSlash = false
				atTokenStart = true
				droppedFirst = false
				droppedFirstFragment = false
			}
			i++
			continue
		}
		// 找键名结束（'='）与值结束（&/;/引号/空白/#）。键名遇 ?/#/; 立即停，
		// 保证 `?foo&token=x` 这类中间无 '=' 时不把 & 后的 token 误并进 foo 键名。
		j := i + 1
		for j < len(content) && content[j] != '=' && content[j] != '&' && content[j] != ';' && content[j] != '?' && content[j] != '"' && content[j] != '\'' && content[j] != '#' && !isSpaceByte(content[j]) {
			j++
		}
		if j >= len(content) || content[j] != '=' {
			// 首参被剥后紧跟无 '=' 的普通片段/参数，分隔符仍须改回入口字符，
			// 否则 ?token=x&mtf 会变成 &mtf、#token=x;mtf 会变成 ;mtf。
			switch {
			case (c == '&' || c == ';') && droppedFirst && !inFragment && !droppedFirstFragment:
				b.WriteByte('?')
				droppedFirst = false
			case (c == '&' || c == ';') && droppedFirstFragment && inFragment:
				b.WriteByte('#')
				droppedFirstFragment = false
			default:
				b.WriteByte(c)
			}
			i++
			continue
		}
		key := content[i+1 : j]
		// 先剥键前导 '/' 再匹配：#/token=SECRET 这类片段路径形态同样剥掉；
		// 剥完仍含 '/' 说明这不是查询参数（如文本里的 a/b=c），原样放行。
		normKey := strings.TrimLeft(key, "/")
		if strings.ContainsRune(normKey, '/') {
			b.WriteByte(c)
			i++
			continue
		}
		if !IsCredentialQueryKey(normKey) {
			// droppedFirst 改写只发生在 query 区：片段里的 & 必须保持 &；
			// 且片段参数不得消费 query 的 droppedFirst（否则 #foo=1&token=x&bar=2
			// 里 bar 的 & 会被误改成 ?）。片段参数原样放行、标记不触。
			if c == '#' {
				b.WriteByte('#')
				droppedFirstFragment = false
				i++
				continue
			}
			if c == '&' || c == ';' {
				// 片段区内的 &（前面出现过 # 且后随片段凭据参数）不能套用
				// query 的 droppedFirst 改写：& 在片段里就是普通分隔符。
				switch {
				case droppedFirst && !inFragment:
					b.WriteByte('?')
				case droppedFirstFragment && inFragment:
					b.WriteByte('#')
				default:
					b.WriteByte(c)
				}
			} else {
				b.WriteByte(c)
			}
			droppedFirst = false
			droppedFirstFragment = false
			i++
			continue
		}
		k := j + 1
		for k < len(content) {
			ch := content[k]
			// 反斜杠转义的引号属于值本身，成对跳过，不能当结束符：
			// 否则 `?token=\"abc\"` 会在转义引号处截断，留下 abc 与半个引号段
			// （凭据残留，且输出不再是合法 YAML）。
			if ch == '\\' && k+1 < len(content) && (content[k+1] == '"' || content[k+1] == '\'') {
				k += 2
				continue
			}
			if ch == '&' || ch == ';' || ch == '"' || ch == '\'' || ch == '#' || isSpaceByte(ch) {
				break
			}
			// flow 结构内的 , } ] 是结构分隔符而不是值的一部分：
			// {url: /g/a.yaml?token=x, name: y} 若不在此终止，逗号会被当成
			// 凭据值吞掉，输出变成非法 YAML。块级标量不受影响
			// （?token=a,b 的逗号仍属值，必须整段剥除）。
			if flowDepth > 0 && (ch == ',' || ch == '}' || ch == ']') {
				break
			}
			k++
		}
		// 仅 ? 记 droppedFirst：若剥的是 # 片段凭据又在 query 已剥首参后出现，
		// 不应把后面的 & 改成 ?（那是 query 区的改写语义）。
		if c == '?' {
			droppedFirst = true
		}
		if c == '#' {
			droppedFirstFragment = true
		}
		i = k
	}
	return b.String()
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }
