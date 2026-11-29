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

//go:embed scp-logo.svg
var EmbeddedSubsCheckProLogo []byte

//go:embed scp-app.svg
var EmbeddedScpAppLogo []byte

//go:embed sing-box.svg
var EmbeddedSingBoxLogo []byte
