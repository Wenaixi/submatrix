package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/goccy/go-yaml"
	"github.com/urfave/cli/v2"
)

func main() {
	if code := runCLI(os.Args); code != 0 {
		os.Exit(code)
	}
}

// runCLI 返回进程退出码。
//
// 为什么不能只靠 main() 里的 os.Exit(1)：
// cli 在命令返回 cli.ExitCoder 时会自己走 HandleExitCoder → OsExiter 直接退出，
// 那条路径不经过 main 的 err 判断；而测试接管了 OsExiter，走的是这里。
// 两处都取一次退出码，才能保证「命令说失败」这件事在两种路径下都成立。
func runCLI(args []string) int {
	app := newApp()
	if err := app.Run(args); err != nil {
		var exitCoder cli.ExitCoder
		if errors.As(err, &exitCoder) {
			fmt.Fprintln(os.Stderr, "错误:", err)
			return exitCoder.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	return 0
}

func newApp() *cli.App {
	return &cli.App{
		Name:        "subctl",
		Usage:       "SubMatrix 无头配置与操作 CLI",
		Description: "精确读取、校验、修改 SubMatrix 的 config.yaml，并触发组订阅落盘。",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "config",
				Aliases: []string{"c"},
				Value:   "config/config.yaml",
				Usage:   "配置文件路径",
			},
		},
		Commands: []*cli.Command{
			validateCmd,
			getCmd,
			setCmd,
			groupsCmd,
			presetsCmd,
		},
	}
}

// loadConfig 读取并解析配置文件为 *config.Config
//
// 【修复 2026-11-30】必须先拷一份默认值再 Unmarshal，与 app/config.go:48 同口径。
//
// 此前这里直接反序列化到零值 config.Config{}，而 saveConfig 又整份 yaml.Marshal
// 覆盖原文件。后果：用户执行一次 subctl set listen-port :9000，
// 文件里**没有显式写**的字段全部变成 Go 零值 —— concurrent: 0、timeout: 0、
// download-timeout: 0、gc-threshold: 0 等等，行为静默改变。
// 实测把 648 行 / 304 条注释的示例配置改成 253 行 / 0 条注释、40+ 个零值键。
func loadConfig(path string) (*config.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	// 与 app 的 loadConfig 保持一致：默认值打底
	cfg := *config.OriginDefaultConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}
	return &cfg, nil
}

// saveConfig 把 *config.Config 写回配置文件。
//
// 【修复 2026-11-30】写前备份 + 原子替换，与 app/atomicfile.go 同口径。
// 此前是裸 os.WriteFile：写一半时进程被杀或磁盘满会留下半截 YAML，
// 而这个项目的「半截配置文件」意味着下次启动解析失败、服务起不来。
//
// 已知限制（未根治）：goccy 的 yaml.Marshal 不保留注释与键序，
// 所以这个命令仍会把配置文件的注释抹掉。根治需要改成行级改键
// （参照 app/config_migrate.go 的 renameKeyLine），属独立工作量。
// 在做到那一步之前，至少保证「不会写坏文件」。
func saveConfig(path string, cfg *config.Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}

	// 1. 备份：保留一份改前的原文，便于人工恢复
	if raw, rerr := os.ReadFile(path); rerr == nil {
		bakPath := fmt.Sprintf("%s.bak.%s", path, time.Now().Format("20060102-150405"))
		if werr := os.WriteFile(bakPath, raw, 0o600); werr != nil {
			return fmt.Errorf("写入备份失败: %w", werr)
		}
	}

	// 2. 原子替换：同目录唯一临时文件（0600）+ rename，绝不留下半截目标文件。
	// 同目录保证 rename 同卷；唯一名避免并发写固定 .tmp 互相覆盖。
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, ".subctl-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("设置临时文件权限失败: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("替换配置文件失败: %w", err)
	}
	return nil
}
