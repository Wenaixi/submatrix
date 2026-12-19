package app

import (
	"log/slog"
	"net/http"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// groupCheckRunForTest 仅测试替换：非 nil 时 handler 的异步执行段改调它，
// 让并发/状态测试不依赖真实检测耗时。生产恒为 nil。
var groupCheckRunForTest func(app *App, name string) error

// triggerGroupCheckHandler 单独启动一个组的拉取节点检测。
// 组名先过白名单（路径穿越防线），组必须存在；已有检测在跑时 409
// （与全量检测共用同一把 checking 互斥，绝不并发双写产物）。
// 互斥抢占必须同步完成：抢占失败回 409、启动前错误回 500，只有真正启动
// 成功后才回 200；运行期错误由异步 goroutine 记日志，不再向客户端报假成功。
func (app *App) triggerGroupCheckHandler(c *gin.Context) {
	name := c.Param("name")
	if !groupNamePattern.MatchString(name) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "组名非法"})
		return
	}
	if config.GlobalConfig == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "配置尚未加载"})
		return
	}
	var grp *config.GroupConfig
	for i := range config.GlobalConfig.Groups {
		if config.GlobalConfig.Groups[i].Name == name {
			grp = &config.GlobalConfig.Groups[i]
			break
		}
	}
	if grp == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "分组不存在: " + name})
		return
	}
	// 禁用组不得回 200「已触发」：checkProxies 的组循环会跳过它，实际零检测。
	// Enabled 是三态指针：nil 表示沿用默认（启用），显式 false 才是禁用。
	// 判断在 claim 之前，checking 根本不会被置位，更谈不上泄漏。
	if grp.Enabled != nil && !*grp.Enabled {
		c.JSON(http.StatusConflict, gin.H{"error": "分组已禁用: " + name})
		return
	}
	started, err := app.claimGroupCheck(name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if !started {
		c.JSON(http.StatusConflict, gin.H{"error": "已有检测正在进行，请稍后再试"})
		return
	}
	go func() {
		var rerr error
		if groupCheckRunForTest != nil {
			rerr = groupCheckRunForTest(app, name)
		} else {
			rerr = app.runGroupCheck(name)
		}
		if rerr != nil {
			slog.Error("单组检测执行失败", "组", name, "error", rerr)
		}
	}()
	c.JSON(http.StatusOK, gin.H{"message": "已触发单组检测", "group": name})
}
