package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
		Description: "精确读取、校验、修改 SubMatrix 的 config.yaml。",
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
// gc-threshold: 0 等等，行为静默改变。
// 实测把 648 行 / 304 条注释的示例配置改成 253 行 / 0 条注释、40+ 个零值键。
func loadConfig(path string) (*config.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	// 与 app 的 loadConfig 保持一致：默认值打底。
	// 浅拷贝后须深拷贝默认非空切片：底层数组与 OriginDefaultConfig 共享，
	// set 直接改元素（如 platforms.0 / name-blocks.0.type）会污染进程内
	// 默认底数组（后续 loadConfig 全继承坏值）。
	// Platforms 为 []string（元素为普通 string，无指针/切片字段），值拷贝足够；
	// NameBlocks 元素为值类型 struct，值拷贝同样足够。
	cfg := *config.OriginDefaultConfig
	if cfg.NameBlocks != nil {
		cfg.NameBlocks = append([]config.NameBlock(nil), cfg.NameBlocks...)
	}
	if cfg.Platforms != nil {
		cfg.Platforms = append([]string(nil), cfg.Platforms...)
	}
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
// GLUE-9 第一步（本轮）：补 Sync（文件 Sync + rename 后目录 Sync）、
// 备份名改唯一（加纳秒后缀）、备份读取失败在目标存在时显式报错中止保存，
// 不再静默跳过。落盘顺序与 app/atomicfile.go 同序：Write → Sync → Close → Rename → 目录 Sync。
//
// 已知限制（未根治）：goccy 的 yaml.Marshal 不保留注释与键序，
// 所以这个命令仍会把配置文件的注释抹掉。根治需要改成行级改键
// （参照 app/config_migrate.go 的 renameKeyLine），属独立工作量。
// 在做到那一步之前，至少保证「不会写坏文件」。
func saveConfig(path string, cfg *config.Config, allowOverwritePaths ...string) error {
	// C8/R5：结构体 Marshal 往返会丢未知键。低成本 map 合并需重写整条
	// 写盘链（键序/注释已注记既有损失），本轮选报错中止：写前递归比对
	// 磁盘 YAML any 树与 Marshal 后 any 树，嵌套未知键（groups/sub-process 等）
	// 指名路径报错且文件不变（或保留键，选报错中止最小实现）。
	if raw, rerr := os.ReadFile(path); rerr == nil {
		unknown, uerr := unknownNestedKeys(raw, cfg, allowOverwritePaths...)
		if uerr != nil {
			return fmt.Errorf("原配置无法安全往返校验，已中止保存: %w", uerr)
		}
		if len(unknown) > 0 {
			return fmt.Errorf("原配置文件含未知键 %v，subctl 结构体往返会丢失它们，已中止保存（请先删除未知键或改用文本编辑）", unknown)
		}
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}
	data, err = dropNilGroupKeys(data, cfg.Groups)
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}

	// 1. 备份：保留一份改前的原文，便于人工恢复。
	// GLUE-9：备份名唯一（纳秒粒度，两份同秒生成不互覆）；目标存在却读不到备份源时
	// 显式报错中止保存（静默跳过等于没有恢复点还写坏了配置）。
	if _, serr := os.Stat(path); serr == nil {
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return fmt.Errorf("读取待备份配置失败，已中止保存: %w", rerr)
		}
		bakPath := fmt.Sprintf("%s.bak.%s", path, time.Now().Format("20060102-150405.000000000"))
		if werr := writeFileSync(bakPath, raw, 0o600); werr != nil {
			return fmt.Errorf("写入备份失败: %w", werr)
		}
	} else if !os.IsNotExist(serr) {
		return fmt.Errorf("检查配置文件失败，已中止保存: %w", serr)
	}

	// 2. 原子替换：同目录唯一临时文件（0600）+ Sync + rename + 目录 Sync，
	// 与 app/atomicfile.go 同序同语义，绝不留下半截/空内容目标文件。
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
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("同步临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("替换配置文件失败: %w", err)
	}
	// 让目录项本身也落盘（Windows 上 Sync 目录会失败，忽略——见 app/atomicfile.go 同口径）。
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	// #18：yaml.Marshal 整份重写会丢失注释与键序（见上方已知限制），明确告知避免误解。
	fmt.Fprintln(os.Stderr, "警告: 本次保存会重写 YAML 并丢失注释/键序；已生成 .bak.* 备份，请按需从备份恢复注释")
	return nil
}

// unknownNestedKeys 递归比对磁盘 YAML any 树与 Marshal(cfg) any 树，
// 返回磁盘有、Marshal 后没有的键路径（如 groups.0.bogus）。
// allowOverwritePaths 是本次 set 显式覆盖的目标路径：其下的旧切片元素与旧 map
// 条目会被整体替换，属于用户明确意图，不作为「未知键 / 切片缩短」拦截。
// fail-closed：解析失败、两棵树类型不符、磁盘切片比序列化树长都返回 error，
// 由 saveConfig 写前中止，禁止把不确定能否安全往返的配置写回磁盘。
// ponytail: map 字段（ProxyServerNameserverPolicy、RuleOverrides.Providers）与
// interface 字段的值是用户数据不是键契约，Marshal 后键集仍在，递归比对天然通过。
func unknownNestedKeys(raw []byte, cfg *config.Config, allowOverwritePaths ...string) ([]string, error) {
	allowed := make(map[string]bool, len(allowOverwritePaths))
	for _, p := range allowOverwritePaths {
		allowed[normalizeYAMLPath(p)] = true
	}
	var disk any
	if err := yaml.Unmarshal(raw, &disk); err != nil {
		return nil, fmt.Errorf("解析原配置失败: %w", err)
	}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("序列化配置失败: %w", err)
	}
	var keep any
	if err := yaml.Unmarshal(out, &keep); err != nil {
		return nil, fmt.Errorf("解析序列化结果失败: %w", err)
	}
	// 已知零值键放行表：Marshal 后 omitempty/零值省略的已知键不是未知键，
	// 不能误报（priority:0 是结构体已知字段，值为 0 时 yaml 省略）。
	knownZeroValued := knownOmittedKeys(cfg)
	var unknown []string
	var walk func(diskV, keepV any, path string) error
	walk = func(diskV, keepV any, path string) error {
		label := path
		if label == "" {
			label = "<root>"
		}
		switch d := diskV.(type) {
		case map[string]any:
			k, ok := keepV.(map[string]any)
			if !ok {
				return fmt.Errorf("磁盘树 %s 类型为 map，序列化树为 %T", label, keepV)
			}
			for key, dv := range d {
				p := key
				if path != "" {
					p = path + "." + key
				}
				kv, ok := k[key]
				if !ok {
					// 区分「结构体已知零值键被省略」「本次 set 显式覆盖」与「真未知键」：
					// 已知键（如 groups.N.priority=0）放行；map 字段整体替换时旧条目的
					// 子键是用户主动丢弃的，也放行；真未知键（bogus）仍拦。
					if _, known := knownZeroValued[p]; known {
						continue
					}
					if underAllowedPath(p, allowed) {
						continue
					}
					unknown = append(unknown, p)
					continue
				}
				if err := walk(dv, kv, p); err != nil {
					return err
				}
			}
			return nil
		case []any:
			karr, ok := keepV.([]any)
			if !ok {
				return fmt.Errorf("磁盘树 %s 类型为切片，序列化树为 %T", label, keepV)
			}
			if len(d) > len(karr) {
				// 例外仅限 set 明确覆盖的切片字段（如 platforms 由 4 项改成 2 项），
				// 其余场景一律 fail-closed 中止保存。
				if !allowed[normalizeYAMLPath(path)] {
					return fmt.Errorf("磁盘树 %s 切片长度 %d 超过序列化树长度 %d（多出的元素会被丢弃）", label, len(d), len(karr))
				}
			}
			for i, dv := range d {
				if i >= len(karr) {
					continue
				}
				if err := walk(dv, karr[i], fmt.Sprintf("%s.%d", path, i)); err != nil {
					return err
				}
			}
			return nil
		default:
			// 磁盘 null 与序列化出的空切片/空 map 语义等价：示例配置里
			// `node-type:`（条目全注释）解析为 nil，而 NodeType []string 无
			// omitempty，Marshal 必为 []。只对空容器放宽；非空容器说明磁盘
			// 内容会被整体覆盖，仍按类型不符中止。
			if diskV == nil && isEmptyContainer(keepV) {
				return nil
			}
			// 标量/空值：序列化树若是容器，说明两侧类型不符。
			switch keepV.(type) {
			case map[string]any, []any:
				return fmt.Errorf("磁盘树 %s 类型为 %T，序列化树为 %T", label, diskV, keepV)
			}
			return nil
		}
	}
	if err := walk(disk, keep, ""); err != nil {
		return nil, err
	}
	return unknown, nil
}

// normalizeYAMLPath 把点号路径逐段归一为小写去 -/_ 形态，
// 用于把 set 支持的结构体字段名（如 Platforms）与 YAML 键名（platforms）对齐。
func normalizeYAMLPath(path string) string {
	segs := strings.Split(path, ".")
	for i, seg := range segs {
		seg = strings.ToLower(strings.TrimSpace(seg))
		seg = strings.ReplaceAll(seg, "-", "")
		seg = strings.ReplaceAll(seg, "_", "")
		segs[i] = seg
	}
	return strings.Join(segs, ".")
}

// isEmptyContainer 判断 v 是否为空切片或空 map。
func isEmptyContainer(v any) bool {
	switch t := v.(type) {
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}
	return false
}

// underAllowedPath 判断 p 是否等于某个显式覆盖路径，或落在其子路径之下。
// map 字段整体替换时旧条目路径形如 proxy-server-nameserver-policy.a.example，
// 而本次 set 的目标是 proxy-server-nameserver-policy。
func underAllowedPath(p string, allowed map[string]bool) bool {
	np := normalizeYAMLPath(p)
	for a := range allowed {
		if np == a || strings.HasPrefix(np, a+".") {
			return true
		}
	}
	return false
}

// knownOmittedKeys 列出「结构体已知但 Marshal 后被省略」的键路径。
// 当前已知 omitempty 零值键只有 groups.N.priority（int，0 省略）与
// name-blocks[].text（string，空省略，omitempty）；其余键无 omitempty，
// 缺键一律按真未知键处理。此表与 config.GroupConfig 的 yaml tag 同步维护。
func knownOmittedKeys(cfg *config.Config) map[string]bool {
	out := map[string]bool{}
	for i := range cfg.Groups {
		out[fmt.Sprintf("groups.%d.priority", i)] = true
		for j := range cfg.Groups[i].NameBlocks {
			out[fmt.Sprintf("groups.%d.name-blocks.%d.text", i, j)] = true
		}
	}
	for j := range cfg.NameBlocks {
		out[fmt.Sprintf("name-blocks.%d.text", j)] = true
	}
	return out
}

// dropNilGroupKeys 把整份 Marshal 输出中三态字段为 nil 的组键删掉：
// NameBlocks==nil 删 name-blocks，FilterProtocols==nil 删 filter-protocols。
// 字段 tag 无 omitempty 时 goccy 把 nil 写成 `key: []`，重载后 nil 变非 nil 空，
// ResolveGroup 不再继承默认（name-blocks 继承全局默认块，filter-protocols
// 默认 [http] 被静默关闭，http 节点被放行检测）。显式空与自定义原样保留；
// 无 nil 组时原样返回。
func dropNilGroupKeys(out []byte, groups []config.GroupConfig) ([]byte, error) {
	hasNil := false
	for _, g := range groups {
		if g.NameBlocks == nil || g.FilterProtocols == nil {
			hasNil = true
			break
		}
	}
	if !hasNil {
		return out, nil
	}
	var probe map[string]any
	if err := yaml.Unmarshal(out, &probe); err != nil {
		return nil, err
	}
	// goccy 把 map[string]any 里的序列解成 []any（元素 map[string]any），
	// 不是 app 侧 struct 探针那样强类型 []map[string]any。
	rawGroups, ok := probe["groups"].([]any)
	// C8：探针与组数不符 = Marshal 输出不可信，继续删键或原样写都会坏三态，
	// 必须报错中止保存，禁止假成功。
	if !ok || len(rawGroups) != len(groups) {
		return nil, fmt.Errorf("序列化探针与组数不符（探针=%v 组数=%d），已中止保存", len(rawGroups), len(groups))
	}
	for i, g := range groups {
		if g.NameBlocks != nil && g.FilterProtocols != nil {
			continue
		}
		m, ok := rawGroups[i].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("序列化探针第 %d 组不是 map，已中止保存", i)
		}
		if g.NameBlocks == nil {
			delete(m, "name-blocks")
		}
		if g.FilterProtocols == nil {
			delete(m, "filter-protocols")
		}
	}
	probe["groups"] = rawGroups
	return yaml.Marshal(probe)
}

// writeFileSync 写单个小文件并 Sync（备份用；原子性由唯一备份名保证，不走 rename）。
func writeFileSync(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
