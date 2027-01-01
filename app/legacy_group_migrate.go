package app

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

// 仅用于测试注入写后重载失败；生产默认调用真实方法。
var legacyApplyConfigAfterSave = func(app *App) (bool, error) {
	return app.ApplyConfigAfterSave()
}

// 仅这三键写进 groups 块。
type legacyGroupBlock struct {
	Name   string   `yaml:"name"`
	Remark string   `yaml:"remark"`
	URLs   []string `yaml:"urls"`
}

// redactLegacyMigrationText 在预览脱敏的基础上，按旧来源原串逐个剥掉 query/userinfo。
// 校验错误里的非法来源可能是非 http(s) 方案或站内相对路径，单靠文本里的 http(s)
// 正则认不出来；逐个替换后仍交给 redactPreviewErrText 兜底其它 URL。
func redactLegacyMigrationText(msg string, urls []string) string {
	for _, u := range urls {
		if u != "" {
			msg = strings.ReplaceAll(msg, u, redactPreviewURL(u))
		}
	}
	return redactPreviewErrText(msg)
}

// migrateLegacyDefaultHandler 把只写全局 sub-urls 的旧配置确认式迁移为
// 一条显式 default 组：只写 name/remark/urls 三个键，保留旧 sub-urls、
// 其它顶层键、注释与行尾；继承字段不固化，分享路径一律不触碰。
func (app *App) migrateLegacyDefaultHandler(c *gin.Context) {
	var (
		status      int
		message     string
		stageErr    error
		legacyURLs  []string
		origData    []byte
		writtenData []byte
		backupPath  string
	)

	_ = app.withConfigWrite(func() error {
		data, err := os.ReadFile(app.configPath)
		if err != nil {
			status, message, stageErr = http.StatusInternalServerError, "读取配置文件失败", err
			return err
		}
		var raw map[string]interface{}
		if err := yaml.Unmarshal(data, &raw); err != nil {
			status, message, stageErr = http.StatusBadRequest, "配置文件当前无法解析", err
			return err
		}
		cfg := *config.OriginDefaultConfig
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			status, message, stageErr = http.StatusBadRequest, "配置文件当前无法解析", err
			return err
		}
		if len(cfg.Groups) > 0 {
			status, message = http.StatusConflict, "已存在显式分组配置，无需迁移"
			return nil
		}
		legacy := config.EffectiveGroups(cfg)
		if len(legacy) == 0 {
			status, message = http.StatusBadRequest, "未找到可迁移的旧默认分组（旧 sub-urls 为空）"
			return nil
		}
		if len(legacy) != 1 || legacy[0].Name != "default" {
			status, message = http.StatusBadRequest, "旧配置的默认分组状态异常，拒绝迁移"
			return nil
		}
		migrated := config.GroupConfig{
			Name:   legacy[0].Name,
			Remark: legacy[0].Remark,
			URLs:   append([]string(nil), legacy[0].URLs...),
		}
		legacyURLs = append([]string(nil), migrated.URLs...)
		if msg := validateGroupEntries([]config.GroupConfig{migrated}); msg != "" {
			status, message = http.StatusBadRequest, redactLegacyMigrationText(msg, legacyURLs)
			return nil
		}
		block, err := yaml.Marshal(struct {
			Groups []legacyGroupBlock `yaml:"groups"`
		}{Groups: []legacyGroupBlock{{
			Name:   migrated.Name,
			Remark: migrated.Remark,
			URLs:   append([]string(nil), migrated.URLs...),
		}}})
		if err != nil {
			status, message, stageErr = http.StatusInternalServerError, "生成分组配置失败", err
			return err
		}
		out := []byte(replaceTopLevelSection(string(data), "groups", strings.TrimRight(string(block), "\n")))
		var probe map[string]interface{}
		if err := yaml.Unmarshal(out, &probe); err != nil {
			status, message, stageErr = http.StatusInternalServerError, "生成的配置无法解析，已取消迁移", err
			return err
		}
		origData = append([]byte(nil), data...)
		if bakPath, berr := backupConfigFile(app.configPath); berr != nil {
			slog.Warn("旧默认组迁移前备份失败，继续写入", "err", redactPreviewErrText(berr.Error()))
		} else if bakPath != "" {
			backupPath = bakPath
			slog.Info("配置已备份", "path", bakPath)
		}
		if err := writeFileAtomic(app.configPath, out, 0o600); err != nil {
			status, message, stageErr = http.StatusInternalServerError, "写回配置文件失败", err
			return err
		}
		writtenData = append([]byte(nil), out...)
		return nil
	})
	if status != 0 {
		if status >= http.StatusInternalServerError {
			if stageErr != nil {
				slog.Error("旧默认组迁移失败", "stage", message, "error", redactLegacyMigrationText(stageErr.Error(), legacyURLs))
			} else {
				slog.Error("旧默认组迁移失败", "stage", message)
			}
		} else {
			slog.Warn("旧默认组迁移被拒绝", "status", status, "error", redactLegacyMigrationText(message, legacyURLs))
		}
		c.JSON(status, gin.H{"error": message})
		return
	}

	// 锁外显式重载：与全部配置写入口同口径，抢不到 CAS/检测中会得到 pending。
	pending, rerr := legacyApplyConfigAfterSave(app)
	if rerr == nil {
		msg := "已创建显式 default 分组"
		if pending {
			msg = "迁移已写入，本轮检测结束后生效"
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "pending": pending, "message": msg})
		return
	}
	slog.Error("旧默认组迁移后重新加载失败", "err", redactLegacyMigrationText(rerr.Error(), legacyURLs))

	// 写后重载失败：只有磁盘仍是本次迁移写出的字节才显式恢复原文，
	// 避免覆盖并发写入的新内容；恢复成功后再尝试一次重载救回内存。
	restored, restoreErr := app.restoreLegacyDefaultBytes(origData, writtenData)
	if restored {
		slog.Warn("旧默认组迁移后重新加载失败，已恢复原配置")
		if _, retryErr := legacyApplyConfigAfterSave(app); retryErr != nil {
			slog.Error("旧默认组迁移已恢复原配置，但重新加载仍失败", "err", redactLegacyMigrationText(retryErr.Error(), legacyURLs))
			c.JSON(http.StatusInternalServerError, gin.H{
				"error": "迁移后重新加载失败，已恢复原配置，但重新加载仍失败，请重启服务",
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "迁移后重新加载失败，已恢复原配置",
		})
		return
	}
	if restoreErr != nil {
		if backupPath != "" {
			slog.Error("旧默认组迁移恢复原配置失败，请人工检查", "err", redactLegacyMigrationText(restoreErr.Error(), legacyURLs), "backup", backupPath)
		} else {
			slog.Error("旧默认组迁移恢复原配置失败", "err", redactLegacyMigrationText(restoreErr.Error(), legacyURLs))
		}
	}
	c.JSON(http.StatusInternalServerError, gin.H{
		"error": "迁移后重新加载失败，恢复失败或配置已被并发修改，请人工检查",
	})
}

// restoreLegacyDefaultBytes 仅在磁盘内容仍等于本次迁移写出的字节时写回迁移前原文。
// 已被并发改写则拒绝覆盖并返回 (false, error)；成功写回返回 (true, nil)。
func (app *App) restoreLegacyDefaultBytes(orig, written []byte) (bool, error) {
	restored := false
	err := app.withConfigWrite(func() error {
		current, err := os.ReadFile(app.configPath)
		if err != nil {
			return fmt.Errorf("读取当前配置失败: %w", err)
		}
		if !bytes.Equal(current, written) {
			return errors.New("配置文件已被并发修改，未覆盖")
		}
		if err := writeFileAtomic(app.configPath, orig, 0o600); err != nil {
			return fmt.Errorf("写回原配置失败: %w", err)
		}
		restored = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return restored, nil
}
