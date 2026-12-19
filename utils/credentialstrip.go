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
	for i < len(content) {
		c := content[i]
		if c == '?' {
			inQuery = true
			inFragment = false
		}
		// # 是片段剥离的入口：# 之后的片段按 ?/& 同口径扫描凭据键。
		// 分号只在 query/fragment 语境里当参数分隔符：普通文本（YAML 值、
		// 节点字段）中的分号不是参数边界，必须逐字保留。
		// &/# 同理要上下文守卫：行内还没出现过 ://、也不在 query/fragment 时，
		// 它们只是普通值字符（YAML 标量、字段值里的 & 与 #），不是参数边界。
		urlCtx := seenScheme || inQuery || inFragment
		isSep := c == '?' || ((c == '&' || c == '#') && urlCtx) || (c == ';' && (inQuery || inFragment))
		// 只有真被当作分隔符的 # 才开启片段态：普通 YAML 值里的 # 是普通字符，
		// 若在此处也置 inFragment，后续 &token= 会被误当片段参数剥掉。
		if c == '#' && isSep {
			inFragment = true
			inQuery = false
		}
		if !isSep {
			b.WriteByte(c)
			if c == ':' && i+2 < len(content) && content[i+1] == '/' && content[i+2] == '/' {
				seenScheme = true
			}
			// 空白或引号结束当前 URL 语境，避免分号/分隔符语义跨行、跨字段串到后文。
			if isSpaceByte(c) || c == '"' || c == '\'' {
				inQuery = false
				inFragment = false
				seenScheme = false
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
