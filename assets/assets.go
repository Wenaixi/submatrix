package assets

import (
	_ "embed"
)

// Sub-Store 已整体移除（2026-11-25）：格式转换改由 converter 包在本地完成，
// 不再需要内嵌官方 JS 与前端面板。
//
// 这里用空白 import：//go:embed 指令依赖 embed 包的初始化，
// 但本文件已不再声明 embed.FS 类型，无需具名引用。

//go:embed Shadowrocket-Rules-CDN.conf
var EmbeddedShadowrocketConfig []byte

//go:embed Mihomo-Rules-126.yaml
var EmbeddedOverrideYaml126 []byte

//go:embed ACL4SSR_Online_Full.yaml
var EmbeddedOverrideYamlACL4SSR []byte

//go:embed Mihomo-Rules-CDN.yaml
var EmbeddedOverrideYamlSinspiredRulesCDN []byte

//go:embed Mihomo-Rules-Lite-CDN.yaml
var EmbeddedOverrideYamlSinspiredRulesLiteCDN []byte

// 新版规则预设（2026-12-13）：骨架 + 规则包的组合形态。
//
// 拆开的原因：多套预设之间只有「规则源」不同，策略组与 DNS/TUN 骨架完全
// 一致。若每套都抄一份两千行模板，改一个端口要改四处，必然前后不一致。
// 现在新增一套规则只加一个 RulePack 文件，骨架永不重复。
//
// 骨架里**没有 proxy-providers**，节点由 save 层以内联 proxies 写入，
// 策略组用 include-all + filter 匹配 —— 因此产物永不出现带凭据的远端直链。
//go:embed Mihomo-Base.yaml
var EmbeddedMihomoBase []byte

//go:embed RulePack-MRS.yaml
var EmbeddedRulePackMRS []byte

//go:embed RulePack-Sukka.yaml
var EmbeddedRulePackSukka []byte

//go:embed RulePack-Minimal.yaml
var EmbeddedRulePackMinimal []byte

// EmbeddedRulePack 按预设标识符返回对应的规则包。
// 返回 nil 表示该预设没有独立规则包（走旧模板路径）。
func EmbeddedRulePack(preset string) ([]byte, bool) {
	switch preset {
	case "mrs":
		return EmbeddedRulePackMRS, true
	case "sukka":
		return EmbeddedRulePackSukka, true
	case "minimal":
		return EmbeddedRulePackMinimal, true
	}
	return nil, false
}

// 此处原有三个品牌图标的 go:embed 声明（scp-logo.svg / scp-app.svg / sing-box.svg），
// 对应变量在全仓零消费者，只把约 23KB 数据白打进二进制。
// 2026-12-05 品牌图标换代时一并删除，模板与前端统一改用 webui/static/icon/brand-mark.png。
