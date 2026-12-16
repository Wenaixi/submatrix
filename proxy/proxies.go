// Package proxies 负责从各类订阅源获取、解析并去重代理节点。
package proxies

import (
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// SubStat 记录订阅链接的总数和成功数
type SubStat struct {
	Total   int
	Success int
	ErrMsg  string // 记录拉取失败的具体原因（只记错误类型与计数，不记正文/凭据）
	Traffic uint64 // 消耗流量
	Size    int    // 订阅文件自身下载的大小
}

// 【r8proxyconf-4 删除】RemoteStat/RemoteStats/SnapshotRemoteStats 原为「远程订阅清单」
// 统计的死链：全仓无写入点（grep 确认），报告 remote_subs 段恒为空、前端无消费。
// 已连同 check 层 buildRemoteSubsYAML 一并删除；报告段缺失为既定事实（清单拉取
// 结果现由 SubStats 承担，见 group_fetch 留痕口径），后续如需恢复须先在真实
// 远程清单拉取点补写入。

var (
	ErrIgnore = errors.New("error-ignore")

	uniqueSubsCount int
	SubStats        = make(map[string]SubStat)
	SubStatsMutex   sync.Mutex

	totalRawHits atomic.Int64
)

// InitMemory 设置内存防护，返回用于恢复原设置的函数，调用方应 defer 执行。
//
// 现在由 app.checkProxies 在整轮检测开始时调用一次（而非每组一次，
// 避免反复设置/恢复造成抖动）。
func InitMemory() (restore func()) {
	gcPercent := 70
	memLimitMB := 0
	if config.GlobalConfig != nil {
		if config.GlobalConfig.GCPercent != 0 {
			gcPercent = config.GlobalConfig.GCPercent
		}
		memLimitMB = config.GlobalConfig.MemoryLimitMB
	}
	prevGC := debug.SetGCPercent(gcPercent)
	restore = func() { debug.SetGCPercent(prevGC) }

	if limit := utils.ResolveMemoryLimit(memLimitMB, 0.75); limit > 0 {
		prevMemLimit := debug.SetMemoryLimit(limit)
		restore = func() {
			debug.SetGCPercent(prevGC)
			debug.SetMemoryLimit(prevMemLimit)
		}
		slog.Info("运行内存上限", "memory", strings.ReplaceAll(utils.FormatTraffic(uint64(limit)), " ", "_"))
	}
	return restore
}

// ClearCache 检测结束后释放包级全局状态
func ClearCache() {
	uniqueSubsCount = 0
	totalRawHits.Store(0)

	subHostBreaker.clear()

	clientMapCache.Range(func(key, value any) bool {
		if c, ok := value.(*http.Client); ok {
			c.CloseIdleConnections()
		}
		clientMapCache.Delete(key)
		return true
	})
}
