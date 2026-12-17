package app

import (
	"log/slog"
	"net/http"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// triggerGroupCheckHandler 单独启动一个组的拉取节点检测。
// 组名先过白名单（路径穿越防线），组必须存在；已有检测在跑时 409
// （与全量检测共用同一把 checking 互斥，绝不并发双写产物）。
func (app *App) triggerGroupCheckHandler(c *gin.Context) {
	name := c.Param("name")
	if !groupNamePattern.MatchString(name) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "组名非法"})
		return
	}
	found := false
	for _, g := range config.GlobalConfig.Groups {
		if g.Name == name {
			found = true
			break
		}
	}
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "分组不存在: " + name})
		return
	}
	if app.checking.Load() {
		c.JSON(http.StatusConflict, gin.H{"error": "已有检测正在进行，请稍后再试"})
		return
	}
	go func() {
		started, ferr := app.triggerGroupCheck(name)
		if ferr != nil {
			slog.Error("单组检测执行失败", "组", name, "error", ferr)
			return
		}
		if !started {
			slog.Warn("单组检测未启动（已在检测中）", "组", name)
		}
	}()
	c.JSON(http.StatusOK, gin.H{"message": "已触发单组检测", "group": name})
}
