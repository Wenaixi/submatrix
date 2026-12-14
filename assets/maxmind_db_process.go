// Package assets 嵌入的资产文件
package assets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/goccy/go-json"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/save/method"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/klauspost/compress/zstd"
	"github.com/oschwald/maxminddb-golang/v2"
)

// 下载与校验判据。
//
// 下载端此前用 http.Get（无 Timeout）且直接写正式路径，于是：
//  1. 对端半开就永久挂住更新 goroutine，而此刻线上库已经被改名挪走；
//  2. 下载窗口内进程被杀（容器重建 / OOM / Ctrl+C）就留下截断文件，
//     OpenMaxMindDB 只要文件存在就跳过解压，地区识别从此长期为空。
const (
	mmdbDownloadTimeout = 300 * time.Second
	mmdbMaxBytes        = 200 << 20
)

// mmdbMinBytes 是「这不像一个 GeoLite2 库」的下限。
// 声明为变量只为让测试用小文件验证判据。
var mmdbMinBytes int64 = 1 << 20

type githubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// OpenMaxMindDB 使用指定路径或默认路径打开 MaxMind 数据库
func OpenMaxMindDB(dbPath string) (*maxminddb.Reader, error) {
	if dbPath != "" {
		return openDBWithArch(dbPath)
	}
	mmdbPath, err := resolveDBPath()
	if err != nil {
		return nil, err
	}

	// 如果数据库不存在，先解压生成
	if _, err := os.Stat(mmdbPath); os.IsNotExist(err) {
		if err := decompressEmbeddedMMDB(mmdbPath); err != nil {
			return nil, err
		}
	}

	db, err := openDBWithArch(mmdbPath)
	if err == nil {
		return db, nil
	}

	// 「文件存在即信任」是历史缺陷的另一半：只在缺失时解压，
	// 解压中途被杀留下的截断文件永远不会重建，只能人工删。
	// 打开失败即视为损坏，删掉重解压一次；再失败才真的报错。
	if rmErr := os.Remove(mmdbPath); rmErr != nil {
		return nil, err
	}
	slog.Warn("内嵌 MaxMind 数据库损坏，已删除并重新解压", "error", err)
	if derr := decompressEmbeddedMMDB(mmdbPath); derr != nil {
		return nil, derr
	}
	return openDBWithArch(mmdbPath)
}

// 根据 GOARCH 选择合适的打开方式
func openDBWithArch(path string) (*maxminddb.Reader, error) {
	if runtime.GOARCH == "386" {
		return openFromBytes(path)
	}
	db, err := maxminddb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("maxmind数据库打开失败: %w", err)
	}
	return db, nil
}

// 解压内置的 MaxMind 数据库到指定路径
//
// 先写 targetPath + ".tmp" 再 rename：
// 直接写目标路径时，解压途中被杀会留下「文件存在但内容截断」的 mmdb，
// 而存在性检查会认为它已就绪，此后每次启动都打不开且不会自愈。
func decompressEmbeddedMMDB(targetPath string) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("创建数据库目录失败: %w", err)
	}

	tmpPath := targetPath + ".tmp"

	zstdDecoder, err := zstd.NewReader(nil)
	if err != nil {
		return fmt.Errorf("zstd解码器创建失败: %w", err)
	}
	defer zstdDecoder.Close()

	file, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("maxmind数据库文件创建失败: %w", err)
	}
	// rename 成功后 tmp 已不存在，这里删不到东西；失败路径靠它清理半截文件
	defer os.Remove(tmpPath)

	if err := zstdDecoder.Reset(bytes.NewReader(EmbeddedMaxMindDB)); err != nil {
		file.Close()
		return err
	}

	if _, err := io.Copy(file, zstdDecoder); err != nil {
		file.Close()
		return fmt.Errorf("maxmind数据库文件解压失败: %w", err)
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("maxmind数据库文件写入失败: %w", err)
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("maxmind数据库文件替换失败: %w", err)
	}
	return nil
}

// 解析数据库存放路径
func resolveDBPath() (string, error) {
	saver, err := method.NewLocalSaver()
	if err != nil {
		return "", err
	}

	if !filepath.IsAbs(saver.OutputPath) {
		saver.OutputPath = filepath.Join(saver.BasePath, saver.OutputPath)
	}

	if err := os.MkdirAll(saver.OutputPath, 0o755); err != nil {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("无法获取当前工作目录: %w", err)
		}
		saver.OutputPath = filepath.Join(cwd, "output")
		if err := os.MkdirAll(saver.OutputPath, 0o755); err != nil {
			return "", fmt.Errorf("无法创建输出目录: %w", err)
		}
	}

	maxminddbDir := filepath.Join(saver.OutputPath, "MaxMindData")

	if err := os.MkdirAll(maxminddbDir, 0o755); err != nil {
		return "", fmt.Errorf("无法创建 MaxMind 输出目录: %w", err)
	}
	return filepath.Join(maxminddbDir, "GeoLite2-Country.mmdb"), nil
}

// 32 位程序使用从内存读取的方式
func openFromBytes(path string) (*maxminddb.Reader, error) {
	runtime.GC() // 释放内存

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取文件到内存失败: %w", err)
	}

	reader, err := maxminddb.OpenBytes(data)
	if err != nil {
		return nil, fmt.Errorf("从字节数组创建reader失败: %w", err)
	}
	return reader, nil
}

// UpdateGeoLite2DB 检查并更新 GeoLite2 数据库
func UpdateGeoLite2DB() error {
	dbPath, err := resolveDBPath()
	if err != nil {
		return fmt.Errorf("解析数据库路径失败: %w", err)
	}

	apiURL := "https://api.github.com/repos/mojolabs-id/GeoLite2-Database/releases/latest"

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return fmt.Errorf("创建请求失败: %w", err)
	}

	token := config.GlobalConfig.GithubToken

	// GitHub 域名：使用 Token 提升速率限制 (未认证 60次/h → 认证 5000次/h)
	utils.InjectGitHubToken(req, token)

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("获取 release 信息失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub API 状态码: %d", resp.StatusCode)
	}

	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return fmt.Errorf("解析 release JSON 失败: %w", err)
	}

	var downloadURL string
	isGhProxy := utils.GetGhProxy()
	for _, asset := range rel.Assets {
		if asset.Name == "GeoLite2-Country.mmdb" {
			downloadURL = asset.BrowserDownloadURL
			if isGhProxy {
				downloadURL = config.GlobalConfig.GithubProxy + asset.BrowserDownloadURL
			}
			break
		}
	}
	if downloadURL == "" {
		return errors.New("未找到 GeoLite2-Country.mmdb 下载地址")
	}

	// 下载（重试 3 次）
	var lastErr error
	for i := 1; i <= 3; i++ {
		if err := installMMDBDownload(downloadURL, dbPath); err != nil {
			lastErr = err
			fmt.Printf("下载失败 (%d/3): %v\n", i, err)
			if i < 3 {
				time.Sleep(1 * time.Second)
			}
			continue
		}
		lastErr = nil
		break
	}

	if lastErr != nil {
		// 旧版本曾在下载前把线上库改名成 .bak；若当前正处于那种残缺状态，先补回去
		restoreStaleMMDBBackup(dbPath)
		return fmt.Errorf("下载失败，已保留原库: %w", lastErr)
	}

	_ = os.Remove(dbPath + ".bak")
	slog.Info("GeoLite2-Country.mmdb 更新完成")
	version := rel.TagName

	if config.GlobalConfig.MaxMindDBUpdateNotify {
		// 使用配置控制通知开关
		utils.SendNotifyGeoDBUpdate(version)
	}

	return nil
}

// installMMDBDownload 把远端库下载到临时文件，校验通过后再原子替换正式路径。
//
// 全程不动线上库：任何一步失败都只删临时文件，正式路径保持上一版完整内容。
func installMMDBDownload(downloadURL, dbPath string) error {
	tmpPath := dbPath + ".tmp"
	// 启动前先清一次：上一轮中断可能留下同名临时文件
	if err := os.Remove(tmpPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("清理临时文件失败: %w", err)
	}
	defer os.Remove(tmpPath)

	if err := downloadFile(downloadURL, tmpPath); err != nil {
		return err
	}
	if err := validateMMDBFile(tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dbPath); err != nil {
		return fmt.Errorf("替换数据库文件失败: %w", err)
	}
	return nil
}

// validateMMDBFile 用两道判据确认下载到的确实是一个可用的库：
// 体积下限（挡错误页、挡截断），以及真的能被 maxminddb 打开。
func validateMMDBFile(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("校验数据库失败: %w", err)
	}
	if st.Size() < mmdbMinBytes {
		return fmt.Errorf("数据库体积异常: %d 字节，低于下限 %d", st.Size(), mmdbMinBytes)
	}
	db, err := openDBWithArch(path)
	if err != nil {
		return fmt.Errorf("数据库校验失败: %w", err)
	}
	_ = db.Close()
	return nil
}

// restoreStaleMMDBBackup 修复旧版本遗留的「线上库缺失、只剩 .bak」状态。
func restoreStaleMMDBBackup(dbPath string) {
	bakPath := dbPath + ".bak"
	if _, err := os.Stat(dbPath); err == nil {
		return
	}
	if _, err := os.Stat(bakPath); err != nil {
		return
	}
	if err := os.Rename(bakPath, dbPath); err == nil {
		slog.Warn("已从 .bak 恢复线上 GeoLite2 库")
	}
}

// downloadFile 下载到指定路径，带超时、体积上限与完整性判据。
func downloadFile(url, path string) error {
	client := &http.Client{Timeout: mmdbDownloadTimeout}

	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP 状态码 %d", resp.StatusCode)
	}

	if resp.ContentLength > mmdbMaxBytes {
		return fmt.Errorf("数据库体积异常: %d 字节，超出上限 %d", resp.ContentLength, int64(mmdbMaxBytes))
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}

	// LimitReader 兜住「谎报 Content-Length 或干脆无限流」
	written, copyErr := io.Copy(out, io.LimitReader(resp.Body, mmdbMaxBytes+1))
	closeErr := out.Close()

	if copyErr != nil {
		return fmt.Errorf("下载中断: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("写入数据库文件失败: %w", closeErr)
	}
	if written > mmdbMaxBytes {
		return fmt.Errorf("下载体积超出上限 %d 字节", int64(mmdbMaxBytes))
	}
	if resp.ContentLength > 0 && written != resp.ContentLength {
		return fmt.Errorf("下载不完整: 期望 %d 字节，实际 %d 字节", resp.ContentLength, written)
	}
	return nil
}
