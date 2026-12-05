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

// 此处原有三个品牌图标的 go:embed 声明（scp-logo.svg / scp-app.svg / sing-box.svg），
// 对应变量在全仓零消费者，只把约 23KB 数据白打进二进制。
// 2026-12-05 品牌图标换代时一并删除，模板与前端统一改用 webui/static/icon/brand-mark.png。
