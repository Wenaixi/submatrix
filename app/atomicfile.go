package app

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// writeFileAtomic 用「临时文件 + 重命名」的方式原子写入文件。
//
// 为什么需要它：os.WriteFile 直接覆盖目标文件，写入过程中若断电、
// 磁盘写满或进程被杀死，会留下半截文件。对本项目的 config.yaml 而言，
// 半截文件意味着下次启动 yaml.Unmarshal 失败、进程退出，服务再也起不来。
// 重命名在同一文件系统内是原子操作，因此要么是旧内容，要么是新内容，
// 绝不会是两者的混合。
//
// 临时文件放在目标文件同目录，保证 rename 不跨文件系统。
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)

	// 用固定后缀命名临时文件，并在失败时清理，避免残留垃圾。
	tmpPath := filepath.Join(dir, base+".tmp")

	if err := os.WriteFile(tmpPath, data, perm); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("写入临时文件失败: %w", err)
	}

	// 确保权限与预期一致：WriteFile 对已存在的临时文件不改权限。
	if err := os.Chmod(tmpPath, perm); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("校正临时文件权限失败: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("重命名临时文件失败: %w", err)
	}
	return nil
}

// backupConfigFile 把当前配置备份为 config.yaml.bak.<时间戳>。
//
// 只保留最近的一份备份：配置写入是低频操作，多份备份会把目录弄乱，
// 且真正需要时用的总是「写入前的那一刻」。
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

	// 清理旧的备份，避免长期运行后目录里堆满历史副本。
	matches, _ := filepath.Glob(path + ".bak.*")
	for _, old := range matches {
		_ = os.Remove(old)
	}

	bakPath := fmt.Sprintf("%s.bak.%s", path, time.Now().Format("20060102-150405"))
	if err := os.WriteFile(bakPath, raw, 0o644); err != nil {
		return "", fmt.Errorf("写入备份文件失败: %w", err)
	}
	return bakPath, nil
}
