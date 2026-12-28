package method

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

const (
	outputDirName = "output"
	fileMode      = 0o644
	dirMode       = 0o755
)

// LocalSaver 处理本地文件保存的结构体
type LocalSaver struct {
	BasePath   string
	OutputPath string
}

// NewLocalSaver 创建新的本地保存器
func NewLocalSaver() (*LocalSaver, error) {
	basePath := utils.GetExternalStorageDir()
	if basePath == "" {
		return nil, fmt.Errorf("获取可执行文件路径失败")
	}

	var outputPath string

	// 获取配置文件的默认保存位置，兼容移动设备
	defaultConfigDir := filepath.Join(utils.GetPrivateStorageDir(), "config")

	cfg := config.Current()
	switch {
	case cfg.OutputDir != "":
		// 用户在配置文件中显式设置了输出目录，直接使用
		outputPath = cfg.OutputDir
	case cfg.ConfigDir != "" && cfg.ConfigDir != defaultConfigDir:
		// 用户主动选择了非默认位置的配置文件，输出目录跟随配置文件所在目录。
		// 默认位置（<exe>/config/）保持原有 <exe>/output/ 行为，不破坏现有部署。
		outputPath = filepath.Join(cfg.ConfigDir, outputDirName)
	default:
		outputPath = filepath.Join(basePath, outputDirName)
	}

	return &LocalSaver{
		BasePath:   basePath,
		OutputPath: outputPath,
	}, nil
}

// SaveToLocal 保存配置到本地文件
func SaveToLocal(yamlData []byte, filename string) error {
	saver, err := NewLocalSaver()
	if err != nil {
		return fmt.Errorf("创建本地保存器失败: %w", err)
	}

	return saver.Save(yamlData, filename)
}

// Save 执行保存操作
func (ls *LocalSaver) Save(yamlData []byte, filename string) error {
	// 确保输出目录存在
	if err := ls.ensureOutputDir(); err != nil {
		return fmt.Errorf("创建输出目录失败: %w", err)
	}

	// 验证输入参数
	if err := ls.validateInput(yamlData, filename); err != nil {
		return err
	}

	// 构建文件路径并原子写入：先写同目录临时文件，再 rename 到目标。
	// 这样即使中途崩溃/断电，也不会留下半截目标文件；目标要么是旧内容，要么是完整新内容。
	targetPath := filepath.Join(ls.OutputPath, filename)
	tmpFile, err := os.CreateTemp(ls.OutputPath, "."+filename+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建临时文件失败 [%s]: %w", filename, err)
	}
	tmpPath := tmpFile.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(yamlData); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("写入临时文件失败 [%s]: %w", filename, err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("同步临时文件失败 [%s]: %w", filename, err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败 [%s]: %w", filename, err)
	}
	if err := os.Chmod(tmpPath, fileMode); err != nil {
		return fmt.Errorf("设置临时文件权限失败 [%s]: %w", filename, err)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("原子替换文件失败 [%s]: %w", filename, err)
	}
	success = true
	slog.Info("保存本地成功", "路径", targetPath)

	return nil
}

// ensureOutputDir 确保输出目录存在
func (ls *LocalSaver) ensureOutputDir() error {
	if _, err := os.Stat(ls.OutputPath); os.IsNotExist(err) {
		if err := os.MkdirAll(ls.OutputPath, dirMode); err != nil {
			return fmt.Errorf("创建目录失败 [%s]: %w", ls.OutputPath, err)
		}
	}
	return nil
}

// validateInput 验证输入参数
func (ls *LocalSaver) validateInput(yamlData []byte, filename string) error {
	if len(yamlData) == 0 {
		return fmt.Errorf("yaml数据为空")
	}

	if strings.TrimSpace(filename) == "" {
		return fmt.Errorf("filename不能为空")
	}

	// 拒绝当前目录/上级目录占位名，避免落成隐藏临时文件或越界语义。
	if filename == "." || filename == ".." {
		return fmt.Errorf("filename包含非法字符: %s", filename)
	}

	// 检查文件名是否包含非法字符
	if filepath.Base(filename) != filename {
		return fmt.Errorf("filename包含非法字符: %s", filename)
	}

	return nil
}
