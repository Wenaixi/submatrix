package app

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"
)

// writeFileAtomic 用「唯一临时文件 + 重命名」的方式原子写入文件。
//
// 为什么需要它：os.WriteFile 直接覆盖目标文件，写入过程中若断电、
// 磁盘写满或进程被杀死，会留下半截文件。对本项目的 config.yaml 而言，
// 半截文件意味着下次启动 yaml.Unmarshal 失败、进程退出，服务再也起不来。
// 重命名在同一文件系统内是原子操作，因此要么是旧内容，要么是新内容，
// 绝不会是两者的混合。
//
// 临时文件必须唯一（os.CreateTemp）：此前所有写盘路径共用同一个
// config.yaml.tmp，两个并发写者会同时截断、交错写同一文件，
// 随后各自的 rename 把混合字节流发布出去 —— 配置损坏。
// 每个写者独占临时文件，rename 才是真正的原子替换。
//
// 落盘顺序：先 Sync 数据，再 Chmod 校正权限，最后 Rename。
// 少了 Sync 时，崩溃时序下 rename 可能先于数据落盘，
// 文件名指向的文件内容仍是空的。
//
// 临时文件放在目标文件同目录，保证 rename 不跨文件系统。
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)

	f, err := os.CreateTemp(dir, base+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	tmpPath := f.Name()
	// 成功路径上 rename 已把文件搬走，这里的 Remove 只会返回不存在；失败路径靠它清垃圾。
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("同步临时文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}

	// CreateTemp 建的权限是 0600，必须校正成目标权限。
	if err := os.Chmod(tmpPath, perm); err != nil {
		return fmt.Errorf("校正临时文件权限失败: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("重命名临时文件失败: %w", err)
	}

	// 让目录项本身也落盘。非 Windows 平台 Sync 失败记 Warn（rename
	// 已成功发布，不回滚结果）；Windows 目录不支持 fsync，维持吞错，
	// 其持久化由文件系统保证。
	if d, derr := os.Open(dir); derr == nil {
		if serr := d.Sync(); serr != nil && runtime.GOOS != "windows" {
			slog.Warn("目录同步失败（rename 已发布，不回滚）", "dir", dir, "err", serr)
		}
		_ = d.Close()
	}
	return nil
}

// backupConfigFile 把当前配置备份为 config.yaml.bak.<纳秒时间戳>。
//
// 两道改动都是为了「备份真的能用来恢复」：
//   - 纳秒粒度：此前只到秒，同一秒内的两次备份同名，后一次把前一次截断，
//     等于没有备份（每次保存都会触发备份，同日多次保存必然撞名）。
//   - 先写新备份、再清理旧的：此前是「先删全部旧备份、再写新备份」，
//     删除与写入之间是零备份窗口，写失败就彻底没有恢复点。
//
// 保留最近 2 份：最新一份万一被外部因素破坏（磁盘坏块、外部改写），
// 还能退到上一份。
//
// 返回值是备份文件的完整路径；源文件不存在时返回空串且不报错
// （首次创建配置的场景没有可备份的内容）。
func backupConfigFile(path string) (string, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return "", nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取待备份配置失败: %w", err)
	}

	bakPath := fmt.Sprintf("%s.bak.%s", path, time.Now().Format("20060102-150405.000000000"))
	// appweb-14：备份内容与原配置同等敏感（含 api-key 等），权限与 config.yaml 一致 0600。
	if err := writeFileAtomic(bakPath, raw, 0o600); err != nil {
		return "", fmt.Errorf("写入备份文件失败: %w", err)
	}

	pruneConfigBackups(path, 2)
	return bakPath, nil
}

// pruneConfigBackups 只保留最近 keep 份配置备份。
// 备份名形如 20060102-150405.000000000，字典序即时间序。
func pruneConfigBackups(path string, keep int) {
	matches, _ := filepath.Glob(path + ".bak.*")
	if len(matches) <= keep {
		return
	}
	sort.Strings(matches)
	for _, old := range matches[:len(matches)-keep] {
		_ = os.Remove(old)
	}
}

// withConfigWrite 串行化 config.yaml 的「读-改-写」整段。
//
// 只锁 writeFileAtomic 不够：真正的丢更新发生在 ReadFile → 行级改写 → 写盘
// 这段跨读写的临界区 —— 两个写者各持整份内容时，rename 再原子也只能保住其中一份。
//
// ponytail: 单把全局锁，配置写盘是低频操作；将来真有高并发写需求再按路径分锁。
func (app *App) withConfigWrite(fn func() error) error {
	app.configWriteMu.Lock()
	defer app.configWriteMu.Unlock()
	return fn()
}
