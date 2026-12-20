package proxies

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	counter     = make(map[string]int)
	counterLock = sync.Mutex{}
)

// PirateFlag 是「未知地区」占位旗：U+1F3F4 U+200D U+2620（黑旗 + ZWJ + 骷髅），
// 不含变体选择符 VS16。
//
// 生产侧与消费侧必须共用这一个字面量：曾出现生产侧写无 VS16 的序列、
// 消费侧按带 VS16 的串做 contains，导致 X 标签抑制永不命中。
const PirateFlag = "\U0001F3F4\u200D\u2620"

// stripVS16 去掉 emoji 变体选择符 U+FE0F。
func stripVS16(s string) string { return strings.ReplaceAll(s, "\uFE0F", "") }

// ContainsPirateFlag 判断 s 是否含海盗旗。
//
// 比较前对两侧都剥 VS16：外部输入（上游节点名、模板）可能带变体选择符，
// 而常量本身不带。不做「带/不带 VS16 两种形态各 contains 一次」的双形态判断，
// 那种写法会随第三种变体再次失效。
func ContainsPirateFlag(s string) bool {
	return strings.Contains(stripVS16(s), stripVS16(PirateFlag))
}

// continentCodes 是大洲码集合，与 ISO 3166-1 的两位国家码在字面上会撞车：
// AS 既是「亚洲」也是「美属萨摩亚」，NA 既是「北美洲」也是「纳米比亚」，
// AF 既是「非洲」也是「阿富汗」，EU 既是「欧洲」也是「欧盟」。
//
// 为什么需要区分：上游 checkip 的 GetAnalyzed 对 CN 节点返回的是
// ipData.ContinentCode（见 checkip@v0.5.6/pkg/ipinfo/analyze.go:33-34），
// 也就是 "AS" 这种大洲码而不是国家码。若直接丢给 CountryCodeToFlag，
// 每个中国节点都会挂上美属萨摩亚旗 🇦🇸，北美节点挂纳米比亚旗 🇳🇦。
var continentCodes = map[string]bool{
	"AS": true, // 亚洲
	"EU": true, // 欧洲
	"AF": true, // 非洲
	"NA": true, // 北美洲
	"SA": true, // 南美洲
	"OC": true, // 大洋洲
	"AN": true, // 南极洲
}

// isContinentCode 判断两位代码是否为大洲码（大写）。
func isContinentCode(code string) bool {
	return continentCodes[code]
}

// Rename 按国家代码生成带国旗与序号的节点名。
// enhancedTag 由调用方传入组级配置，决定是否追加位置角标。
func Rename(name, countryCodeTag string, enhancedTag bool) string {
	// 大洲码不能当国家码拼国旗：上游对 CN 节点返回 "AS"，那是「亚洲」，
	// 而 ISO 里 AS 是美属萨摩亚。命中大洲码时按「无位置信息」处理，
	// 走海盗旗兜底，宁可显示未知旗也不要显示错误的国旗。
	flagName := name
	if isContinentCode(strings.ToUpper(name)) {
		flagName = ""
	}
	flag := CountryCodeToFlag(flagName)

	key, label := name, name
	if enhancedTag {
		if countryCodeTag != "" {
			key, label = countryCodeTag, countryCodeTag
		} else if name != "" {
			// 添加 "ˣ" 角标, 例如: "HKˣ", 以做区分
			label = name + "ˣ"
			key = label
		}
	}

	counterLock.Lock()
	counter[key]++
	n := counter[key]
	counterLock.Unlock()

	return flag + label + "_" + strconv.Itoa(n)
}

// ResetRenameCounter 将所有计数器重置为 0
func ResetRenameCounter() {
	counterLock.Lock()
	defer counterLock.Unlock()

	counter = make(map[string]int)
}

// twoASCIILetters 匹配「恰好两个 ASCII 字母」。
//
// 必须用正则而不是 len(code) != 2：len 数的是字节数，
// 两个字节的单字符（如 "é"、"ł"）也会通过长度检查，
// 然后 []rune(code)[1] 因 rune 只有 1 个而越界 panic。
// 前端 namingPreviewCore.js 早已用这个正则，后端此前没有对齐。
var twoASCIILetters = regexp.MustCompile(`^[A-Za-z]{2}$`)

// countryNames 是节点名 country 块用的「两字母代码 → 简体中文地区名」对照。
//
// 为什么只收这些：节点名是要显示在客户端列表里的，越短越好。
// 常见机场落地地区基本都在这里；没登记的地区回退成代码本身，
// 与 isContinentCode 的「宁可显示未知，也不要显示错误」同一个口径。
//
// 大洲码（AS/EU/AF/NA/SA/OC/AN）在 CountryDisplay 里先于本表短路：
// 它们与真实国家码撞车（SA 既是南美洲也是沙特），查表只会得到矛盾的名字。
var countryNames = map[string]string{
	"HK": "香港", "TW": "台湾", "MO": "澳门",
	"JP": "日本", "KR": "韩国", "KP": "朝鲜",
	"SG": "新加坡", "MY": "马来西亚", "TH": "泰国", "VN": "越南",
	"PH": "菲律宾", "ID": "印尼", "IN": "印度", "PK": "巴基斯坦",
	"US": "美国", "CA": "加拿大", "MX": "墨西哥", "BR": "巴西",
	"AR": "阿根廷", "CL": "智利", "PE": "秘鲁", "CO": "哥伦比亚",
	"GB": "英国", "IE": "爱尔兰", "FR": "法国", "DE": "德国",
	"NL": "荷兰", "BE": "比利时", "LU": "卢森堡", "CH": "瑞士",
	"AT": "奥地利", "IT": "意大利", "ES": "西班牙", "PT": "葡萄牙",
	"SE": "瑞典", "NO": "挪威", "DK": "丹麦", "FI": "芬兰",
	"IS": "冰岛", "PL": "波兰", "CZ": "捷克", "SK": "斯洛伐克",
	"HU": "匈牙利", "RO": "罗马尼亚", "BG": "保加利亚", "GR": "希腊",
	"UA": "乌克兰", "RU": "俄罗斯", "TR": "土耳其", "IL": "以色列",
	"AE": "阿联酋", "SA": "沙特", "QA": "卡塔尔", "KW": "科威特",
	"EG": "埃及", "ZA": "南非", "NG": "尼日利亚", "KE": "肯尼亚",
	"AU": "澳大利亚", "NZ": "新西兰", "CN": "中国",
}

// CountryDisplay 生成节点名 country 块的产物：国旗 + 中文地区名。
//
// 与 Rename 的区别：Rename 是旧的「国旗+角标+计数器」整体方案，
// 这里的 country 块只负责「这个节点在哪」这一段，计数器由 index 块承担。
func CountryDisplay(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	// 大洲码不能当国家码拼国旗：上游对 CN 节点返回 "AS"（亚洲），
	// 而 ISO 里 AS 是美属萨摩亚。与 Rename 同一个口径，走海盗旗兜底。
	//
	// 命中大洲码时直接返回，不再查 countryNames：SA 既是南美洲也是沙特，
	// 只清国旗再查表会得到「海盗旗 + 沙特」这种自相矛盾的产物
	// （旗说不认识，名字却断言是沙特）。既然无法区分大洲码与国家码，
	// 就与 Rename 一致地按「无位置信息」处理，名字保留代码本身。
	if isContinentCode(strings.ToUpper(code)) {
		return PirateFlag + " " + strings.ToUpper(code)
	}
	flag := CountryCodeToFlag(code)
	name := countryNames[strings.ToUpper(code)]
	if name == "" {
		// 未登记（含大洲码）回退成代码本身，不看中文名表也不猜
		name = strings.ToUpper(code)
	}
	return flag + " " + name
}

func CountryCodeToFlag(code string) string {
	if !twoASCIILetters.MatchString(code) {
		return PirateFlag
	}

	code = strings.ToUpper(code)

	r1 := rune(code[0]-'A') + 0x1F1E6
	r2 := rune(code[1]-'A') + 0x1F1E6

	return string([]rune{r1, r2})
}
