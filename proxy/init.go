package proxies

import (
	"log/slog"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// InitEnvironment 初始化代理环境变量并设置 utils.IsSysProxyAvailable /
// utils.IsGhProxyAvailable 两个全局标志。
//
// 【修复 2026-11-30】此函数原先叫 initEnvironment 且**只被 GetProxies 调用**，
// 而 GetProxies 在生产路径上已无任何调用者（生产走
// app.checkProxies → check.CheckGroup → FetchGroupProxies）。
// 后果：utils.IsSysProxyAvailable 在按组架构下从未被设置，恒为零值 false，
// 而 proxy/fetch.go 的拉取策略以它为前置门槛 —— 用户配了 system-proxy 也永不生效，
// 且日志里没有任何提示。现在改名为导出函数，由 app.checkProxies 入口调用一次。
func InitEnvironment() {
	slog.Info("获取系统代理和 Github 代理状态")
	utils.IsSysProxyAvailable = utils.GetSysProxy()
	utils.IsGhProxyAvailable = utils.GetGhProxy()
	if utils.IsSysProxyAvailable {
		slog.Info("", "-system-proxy", config.GlobalConfig.SystemProxy)
	}
	if utils.IsGhProxyAvailable {
		slog.Info("", "-github-proxy", config.GlobalConfig.GithubProxy)
	}
}

// initEnvironment 保留旧名以兼容包内既有调用点。
func initEnvironment() { InitEnvironment() }
