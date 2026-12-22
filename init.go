// init.go - 内核
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	_ "net/http/pprof"
	"os"
	"strconv"
	"strings"

	"github.com/Wenaixi/submatrix/app"
	"github.com/lmittmann/tint"
	mihomoLog "github.com/metacubex/mihomo/log"
)

var (
	Version       = "dev"
	CurrentCommit = "unknown"
)

func init() {
	// 设置依赖库日志级别
	if os.Getenv("MIHOMO_DEBUG") != "" {
		mihomoLog.SetLevel(mihomoLog.DEBUG)
	} else {
		mihomoLog.SetLevel(mihomoLog.SILENT)
	}

	// 1. 初始化基础的文件日志 (此时底层已经执行过 SetDefault 纯文件输出了)
	fileHandler, err := app.InitLoggerFile()

	// 2. CLI 需要额外的带颜色的终端输出
	logLevel := app.GetLogLevel()
	consoleHandler := tint.NewTextHandler(os.Stdout, &tint.Options{
		Level:      logLevel,
		TimeFormat: "01-02 15:04:05",
	})

	// 3. 组合双向输出并覆盖刚才的默认设置
	if err == nil && fileHandler != nil {
		slog.SetDefault(slog.New(&multiHandler{console: consoleHandler, file: fileHandler}))
	} else {
		// 如果文件路径有问题，降级到纯终端输出
		slog.SetDefault(slog.New(consoleHandler))
	}

	// 注：旧实例清理已移到 main()，在 flag.Parse 之后调用 utils.PurgeStaleInstances。
	// init() 早于参数解析，拿不到 -f 指定的配置文件路径，而判据需要它。

	if os.Getenv("SUBS_CHECK_RESTARTED") == "1" {
		fmt.Println("\033[32m重启成功\033[0m")
	}
	fmt.Println("==================== SubMatrix ====================")
	fmt.Println("SubMatrix 订阅分组与节点检测管理系统")
	fmt.Println("1. 项目地址：https://github.com/Wenaixi/submatrix")
	fmt.Println("2. 官方镜像：docker.io/wenxiloveyou/submatrix:latest")
	fmt.Println("3. 统一端口：:8199 (WebUI 管理、订阅分发与多格式转换同端口)")
	fmt.Println("===================================================")

	if pprofEnabled(os.Getenv("SUB_CHECK_PPROF")) {
		// 在调试模式下启动 pprof 服务器
		go func() {
			slog.Info("Starting pprof server on :61000")
			if err := http.ListenAndServe(":61000", nil); err != nil {
				slog.Error("Failed to start pprof server", "error", err)
			}
		}()
	}
}

// pprofEnabled 解析 SUB_CHECK_PPROF：仅 Go 布尔真值（1/true 等）开启。
// 空值与 false/0 一律关闭；无法解析的值按关闭处理并告警，
// 避免把垃圾值误当成「开启」而在 :61000 无鉴权暴露 pprof。
func pprofEnabled(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	enabled, err := strconv.ParseBool(s)
	if err != nil {
		slog.Warn("SUB_CHECK_PPROF 值无法解析，按关闭处理", "value", s)
		return false
	}
	return enabled
}

// 多输出处理器 - 简化版本
type multiHandler struct {
	console slog.Handler
	file    slog.Handler
}

func (h *multiHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.console.Enabled(ctx, level) || h.file.Enabled(ctx, level)
}

func (h *multiHandler) Handle(ctx context.Context, r slog.Record) error {
	// 复制记录，避免竞态条件
	r2 := r.Clone()

	// 终端输出 - 带颜色
	if err := h.console.Handle(ctx, r); err != nil {
		return err
	}

	// 文件输出 - 不带颜色
	return h.file.Handle(ctx, r2)
}

func (h *multiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &multiHandler{
		console: h.console.WithAttrs(attrs),
		file:    h.file.WithAttrs(attrs),
	}
}

func (h *multiHandler) WithGroup(name string) slog.Handler {
	return &multiHandler{
		console: h.console.WithGroup(name),
		file:    h.file.WithGroup(name),
	}
}
