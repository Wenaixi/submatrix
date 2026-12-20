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
	// 没有 ? # & ; 就不存在参数边界，剥离必然是恒等变换：
	// 直接原样返回，免去为整份订阅文本分配 Builder 并逐字节重扫。
	if !strings.ContainsAny(content, "?#&;") {
		return content, false
	}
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
	// atTokenStart 标记下一个写出的字节是否是当前词的首字节。
	atTokenStart := true
	// wordStart 是当前词的首字节下标：配合 atTokenStart 在 ?/# 处取出
	// 完整词，而不是边扫边猜「词里出现过什么字符」。
	wordStart := 0
	// curKey 是当前行最近一个 `key:` 的键名（取末段小写，ws-opts.path → path），
	// 换行即清空。它给出键上下文：password/path 这类非 URL 键的值里，
	// '?'、'#' 属于值本身，不是 query/fragment 入口。
	curKey := ""
	// flowDepth 记录 YAML flow 结构（{ [）的嵌套深度。值扫描只在 flow 内
	// 把 , } ] 当结束符：块级标量的逗号是值本身（?token=a,b 整段都是凭据），
	// flow 内才可能是结构分隔符。
	flowDepth := 0
	for i < len(content) {
		c := content[i]
		urlCtx := seenScheme || inQuery || inFragment
		// 当前词的完整内容；词首尚未写出任何字节时为空（如行首的 '#'）。
		word := ""
		if !atTokenStart {
			word = content[wordStart:i]
		}
		isSep := false
		switch c {
		case '?':
			if urlCtx || entersURL(word, curKey) {
				isSep = true
				inQuery = true
				inFragment = false
			}
		case '&', '#':
			if c == '&' {
				isSep = urlCtx
			} else if urlCtx || entersURL(word, curKey) {
				isSep = true
				inFragment = true
				inQuery = false
			}
		case ';':
			isSep = inQuery || inFragment
		}
		if !isSep {
			b.WriteByte(c)
			// 词首字节才更新 wordStart；冒号是键值分隔，不算词内容。
			if atTokenStart && !isSpaceByte(c) && c != ':' {
				wordStart = i
			}
			if c == ':' {
				switch {
				case i+2 < len(content) && content[i+1] == '/' && content[i+2] == '/':
					// scheme 的冒号不是键分隔符。
					seenScheme = true
					curKey = ""
				case isKeyWord(content[wordStart:i]) && colonStartsValue(content, i):
					curKey = normalizeKey(content[wordStart:i])
				}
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
				atTokenStart = true
				droppedFirst = false
				droppedFirstFragment = false
				if c == '\n' || c == '\r' {
					curKey = ""
				}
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
			// 值只吃到真正的参数边界：& 分隔参数，引号/空白结束字段，# 进入片段。
			// ';' 刻意不算边界：它可能只是凭据值的一部分（?token=abc;def），
			// 在此截断会把凭据尾巴 def 当普通参数留在输出里。宁可过剥后续参数，
			// 也不输出半个凭据（用户填的凭据可是任意字符串，不保证纯字母数字）。
			if ch == '&' || ch == '"' || ch == '\'' || ch == '#' || isSpaceByte(ch) {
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

// entersURL 判断当前 ?/# 是否开启 URL 的 query/fragment 语义。
// 判据是「整词 + 键上下文」的正向证据，而不是词里是否出现过某个字符：
//   - URL 类键（url/host/server 等）：值整体按 URL 处理；
//   - password/path 等非 URL 键：一律豁免，值里的 ?/# 属于值本身；
//   - 未知键：只认根路径（/group/a/all.yaml），与历史行为一致；
//   - 无键上下文：非空词按 host 处理（host?token=、example.com#token=）。
//
// 已有 scheme 的文本由调用方的 urlCtx 先行命中，不经过本函数。
func entersURL(word, key string) bool {
	if key != "" {
		if nonURLKeys[key] {
			return false
		}
		if isURLKey(key) {
			return true
		}
		return strings.HasPrefix(word, "/")
	}
	return word != ""
}

// nonURLKeys 是「值是普通标量而非 URL」的键名末段（小写）。
// 命中即豁免：password: /abc?token=x 里的 '?' 是密码字符，不是 query 入口。
// 只影响无 scheme 的文本；带 https:// 的值仍由 urlCtx 正常剥除。
//
// ponytail: 键名启发式只覆盖常见字段；若将来出现新的普通标量键误伤，
// 正确的升级路径是按 YAML 结构解析而不再扩这张表。
var nonURLKeys = map[string]bool{
	"password": true, "passwd": true, "pwd": true, "secret": true,
	"token": true, "key": true, "uuid": true, "path": true,
	"name": true, "note": true, "description": true, "remark": true,
	"user": true, "username": true, "cipher": true, "flow": true,
	"sni": true, "servername": true, "public-key": true, "short-id": true,
	"private-key": true, "pre-shared-key": true, "obfs-password": true,
}

// isURLKey 判断键名末段是否 URL 类字段：*url/*uri 后缀，或 host/server 等。
func isURLKey(k string) bool {
	if strings.HasSuffix(k, "url") || strings.HasSuffix(k, "uri") {
		return true
	}
	switch k {
	case "host", "hostname", "server", "endpoint", "address", "link", "href", "proxy":
		return true
	}
	return false
}

// normalizeKey 取键名末段并小写：ws-opts.path → path，Proxy-Providers.URL → url。
func normalizeKey(k string) string {
	if idx := strings.LastIndexByte(k, '.'); idx >= 0 {
		k = k[idx+1:]
	}
	return strings.ToLower(k)
}

// isKeyWord 判断冒号前的词是否像 YAML/JSON 键名。
// 排除 127.0.0.1 这类数字开头的主机与 IPv6 片段，避免把 host:port 当键。
func isKeyWord(w string) bool {
	if w == "" {
		return false
	}
	c := w[0]
	if c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') {
		return false
	}
	for i := 1; i < len(w); i++ {
		c = w[i]
		if c == '_' || c == '-' || c == '.' ||
			(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		return false
	}
	return true
}

// colonStartsValue 判断冒号后是否紧跟值（空白、引号、flow 起始或行尾）。
// 用于排除 host:port（冒号后是数字）与普通标量内部的冒号。
func colonStartsValue(s string, i int) bool {
	if i+1 >= len(s) {
		return true
	}
	switch s[i+1] {
	case ' ', '\t', '\r', '\n', '"', '\'', '{', '[':
		return true
	}
	return false
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }
