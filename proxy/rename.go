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

func CountryCodeToFlag(code string) string {
	if !twoASCIILetters.MatchString(code) {
		return "🏴‍☠"
	}

	code = strings.ToUpper(code)

	r1 := rune(code[0]-'A') + 0x1F1E6
	r2 := rune(code[1]-'A') + 0x1F1E6

	return string([]rune{r1, r2})
}
