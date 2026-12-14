package assets

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/goccy/go-json"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

// UpdateGeoLite2ASNDB 从 free release 下载 GeoLite2-ASN.mmdb。
//
// 为什么不内嵌：ASN 库解压后约 50MB，内嵌会让二进制翻倍，而它只是
// 「在线查询全部失败时的退路」。采用与 Country 库一致的运行时下载，
// 并复用 installMMDBDownload 的「临时文件 + 校验 + 原子替换」流程。
//
// 失败语义：返回 error 供 cron 记录，但**调用方不依赖它**——
// 缺库时 ISP 判定直接走在线探测，功能不受影响。
func UpdateGeoLite2ASNDB() error {
	dbPath := resolveASNPath()
	if dbPath == "" {
		return errors.New("解析 ASN 库路径失败")
	}

	apiURL := "https://api.github.com/repos/mojolabs-id/GeoLite2-Database/releases/latest"

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return fmt.Errorf("创建请求失败: %w", err)
	}
	utils.InjectGitHubToken(req, config.GlobalConfig.GithubToken)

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
		if asset.Name == "GeoLite2-ASN.mmdb" {
			downloadURL = asset.BrowserDownloadURL
			if isGhProxy {
				downloadURL = config.GlobalConfig.GithubProxy + asset.BrowserDownloadURL
			}
			break
		}
	}
	if downloadURL == "" {
		return errors.New("未找到 GeoLite2-ASN.mmdb 下载地址")
	}

	var lastErr error
	for i := 1; i <= 3; i++ {
		if err := installMMDBDownload(downloadURL, dbPath); err != nil {
			lastErr = err
			slog.Debug("下载 GeoLite2-ASN 失败", "attempt", i, "error", err)
			if i < 3 {
				time.Sleep(1 * time.Second)
			}
			continue
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return fmt.Errorf("下载 GeoLite2-ASN 失败，已保留原库: %w", lastErr)
	}

	// 下载成功后清空缓存，让下一次查询用上新库。
	CloseASNReader()
	slog.Info("GeoLite2-ASN.mmdb 更新完成", "path", dbPath)
	return nil
}

// EnsureASNDB 尽力保证 ASN 库可用：不存在时尝试下载一次。
//
// 供首次检测前的预热调用。任何失败都只记 Debug 日志并返回 false，
// 绝不阻塞检测流程——它只是一个可选的降级数据源。
func EnsureASNDB() bool {
	path := resolveASNPath()
	if path == "" {
		return false
	}
	if _, err := os.Stat(path); err == nil {
		return true
	}
	if err := UpdateGeoLite2ASNDB(); err != nil {
		slog.Debug("ASN 库预热失败，ISP 判定将继续使用在线探测", "error", err)
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}
