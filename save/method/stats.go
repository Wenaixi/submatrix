package method

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// StatsSaver 处理本地文件保存的结构体
type StatsSaver struct {
	BasePath  string
	StatsPath string
}

// NewStatsSaver 创建新的本地保存器
func NewStatsSaver() (*StatsSaver, error) {
	basePath := utils.GetExternalStorageDir()
	if basePath == "" {
		return nil, fmt.Errorf("获取可执行文件路径失败")
	}

	var outputPath string

	// 获取配置文件的默认保存位置，兼容移动设备
	defaultConfigDir := filepath.Join(utils.GetPrivateStorageDir(), "config")

	switch {
	case config.GlobalConfig.OutputDir != "":
		// 用户在配置文件中显式设置了输出目录，直接使用
		outputPath = config.GlobalConfig.OutputDir
	case config.GlobalConfig.ConfigDir != "" && config.GlobalConfig.ConfigDir != defaultConfigDir:
		// 用户主动选择了非默认位置的配置文件，输出目录跟随配置文件所在目录。
		// 默认位置（<exe>/config/）保持原有 <exe>/output/ 行为，不破坏现有部署。
		outputPath = filepath.Join(config.GlobalConfig.ConfigDir, outputDirName)
	default:
		outputPath = filepath.Join(basePath, outputDirName)
	}

	statsPath := filepath.Join(outputPath, "stats")
	return &StatsSaver{
		BasePath:  basePath,
		StatsPath: statsPath,
	}, nil
}

// SaveToStats 保存配置到本地文件
func SaveToStats(yamlData []byte, filename, message string) error {
	saver, err := NewStatsSaver()
	if err != nil {
		return fmt.Errorf("创建本地保存器失败: %w", err)
	}

	return saver.Save(yamlData, filename, message)
}

// Save 执行保存操作
func (ls *StatsSaver) Save(yamlData []byte, filename, message string) error {
	// 确保输出目录存在
	if err := ls.ensureStatsDir(); err != nil {
		return fmt.Errorf("创建输出目录失败: %w", err)
	}

	// 验证输入参数
	if err := ls.validateInput(yamlData, filename); err != nil {
		return err
	}

	// 构建文件路径并保存
	filepath := filepath.Join(ls.StatsPath, filename)

	if err := writeFileAtomic(filepath, yamlData); err != nil {
		return fmt.Errorf("写入文件失败 [%s]: %w", filename, err)
	}
	if message == "" {
		message = "保存订阅统计成功"
	}
	slog.Info(message, "路径", filepath)

	return nil
}

// writeFileAtomic 原子落盘：同目录唯一临时文件写完后再 rename 覆盖目标。
//
// 直接 os.WriteFile 是先截断再写，而 subs-analysis.yaml 同时被
// /api/analysis-report 无锁读取：读落在截断与写完之间会拿到空/半截 YAML，
// 前端统计整页显示 0；进程在写中途被杀还会留下永久半截文件。
// 临时名带随机后缀，避免两次并发写在同一临时文件上互覆（同 save.writeGroupFile）。
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	// rename 之前先把数据刷盘，否则崩溃时序下文件名可能指向空内容。
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	// CreateTemp 固定 0600，改回与既有产物一致的权限。
	if err := os.Chmod(tmpPath, fileMode); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		// Windows 上 os.ReadFile 打开目标时不共享删除，读者恰好持有时
		// rename 返回 Access is denied。读窗口极短，短暂重试即可越过。
		for i := 0; i < 20 && runtime.GOOS == "windows"; i++ {
			time.Sleep(25 * time.Millisecond)
			if rerr := os.Rename(tmpPath, path); rerr == nil {
				return nil
			}
		}
		cleanup()
		return err
	}
	return nil
}

// ensureStatsDir 确保输出目录存在
func (ls *StatsSaver) ensureStatsDir() error {
	if _, err := os.Stat(ls.StatsPath); os.IsNotExist(err) {
		if err := os.MkdirAll(ls.StatsPath, dirMode); err != nil {
			return fmt.Errorf("创建目录失败 [%s]: %w", ls.StatsPath, err)
		}
	}
	return nil
}

// validateInput 验证输入参数
func (ls *StatsSaver) validateInput(yamlData []byte, filename string) error {
	if len(yamlData) == 0 {
		return fmt.Errorf("yaml数据为空")
	}

	if filename == "" {
		return fmt.Errorf("filename不能为空")
	}

	// 检查文件名是否包含非法字符
	if filepath.Base(filename) != filename {
		return fmt.Errorf("filename包含非法字符: %s", filename)
	}

	return nil
}
