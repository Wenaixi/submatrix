package app

import "github.com/Wenaixi/submatrix/config"

// Sub-Store 移除后残留的常量与辅助逻辑。
//
// 这些符号原先由 substore 包导出。Sub-Store 于 2026-11-25 整体删除
// （格式转换改由 converter 包在本地完成），但其中几个仍被主程序使用：
//
//   - subInfoPath    订阅流量信息路由，由 app/sub_info.go 自己注册
//   - singbox 版本号 前端状态页展示
//
// 放在这里而不是删掉，是因为它们属于主程序自身的能力，与 Sub-Store 无关，
// 只是当初恰好定义在 substore 包里。

const (
	// subInfoPath 是订阅流量信息路由路径。
	subInfoPath = "/sub-info"
	// defaultLatestSingboxVer 是 sing-box 最新版的默认版本号。
	defaultLatestSingboxVer = "1.14"
	// defaultExtraSingboxVer 是 sing-box iOS 兼容版的默认版本号。
	defaultExtraSingboxVer = "1.15-pre"
)

// singboxLatestVersion 返回当前生效的 sing-box 最新版版本号。
// 配置里写了就用配置的，否则用默认值。
func singboxLatestVersion() string {
	if config.GlobalConfig == nil {
		return defaultLatestSingboxVer
	}
	if v := config.GlobalConfig.SingboxLatest.Version; v != "" {
		return v
	}
	return defaultLatestSingboxVer
}

// singboxExtraVersion 返回当前生效的 sing-box iOS 兼容版版本号。
func singboxExtraVersion() string {
	if config.GlobalConfig == nil {
		return defaultExtraSingboxVer
	}
	if v := config.GlobalConfig.SingboxExtra.Version; v != "" {
		return v
	}
	return defaultExtraSingboxVer
}
