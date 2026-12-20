// 未接线、勿直接接线使用，含凭据处理面。
package method

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
)

var (
	webdavMaxRetries = 3
	webdavRetryDelay = 2 * time.Second
)

// WebDAVUploader 处理 WebDAV 上传的结构体
type WebDAVUploader struct {
	client   *http.Client
	baseURL  string
	username string
	password string
}

// NewWebDAVUploader 创建新的 WebDAV 上传器
func NewWebDAVUploader() *WebDAVUploader {
	webdavURL := config.GlobalConfig.WebDAVURL
	if _, err := url.Parse(webdavURL); err != nil {
		slog.Error("WebDAV URL 配置错误，无法解析", "url", webdavURL, "error", err)
		return nil
	}

	transport := &http.Transport{}
	if proxyURL := webdavProxy(webdavURL, utils.GetSysProxy, func() string {
		return config.GlobalConfig.SystemProxy
	}); proxyURL != nil {
		transport.Proxy = http.ProxyURL(proxyURL)
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
	}

	return &WebDAVUploader{
		client:   client,
		baseURL:  config.GlobalConfig.WebDAVURL,
		username: config.GlobalConfig.WebDAVUsername,
		password: config.GlobalConfig.WebDAVPassword,
	}
}

// webdavProxy 返回 WebDAV 请求应使用的代理地址；nil 表示直连。
//
// 本机判定必须用纯文本回环判定（utils.IsLoopbackLiteralURL，零 DNS），
// 不能用 utils.IsLocalURL：后者在 DNS 解析失败时保守返回 true，
// 离线环境下会把公网 WebDAV 误判成本地地址而强制直连，
// 明明配置了系统代理反而连不上。其余地址一律交给代理配置决定：
// 本地解析不了不代表代理端也解析不了。
//
// detectProxy / systemProxy 以函数传入：回环地址不触发系统代理探测（保持原有惰性），
// 测试也可以注入结果而不依赖真实网络。
func webdavProxy(webdavURL string, detectProxy func() bool, systemProxy func() string) *url.URL {
	if utils.IsLoopbackLiteralURL(webdavURL) {
		slog.Debug("WebDAV 地址为回环字面量，将不使用代理", "URL", webdavURL)
		return nil
	}
	if !detectProxy() {
		slog.Debug("未配置系统代理，将直连远程 WebDAV", "URL", webdavURL)
		return nil
	}
	proxyStr := strings.TrimSpace(systemProxy())
	if proxyStr == "" {
		// 探测命中的常见端口不会写回配置，此时地址为空：
		// 构造空代理会让每个请求都拨号失败，不如直连。
		slog.Debug("系统代理地址为空，将直连远程 WebDAV", "URL", webdavURL)
		return nil
	}
	slog.Debug("将为远程 WebDAV 配置代理", "URL", webdavURL, "proxy", proxyStr)
	proxyURL, err := url.Parse(proxyStr)
	if err != nil {
		slog.Error("解析配置中的代理 URL 失败，将不使用代理", "proxy_url", proxyStr, "error", err)
		return nil
	}
	return proxyURL
}

// UploadToWebDAV 上传数据到 WebDAV 的入口函数
func UploadToWebDAV(yamlData []byte, filename string) error {
	uploader := NewWebDAVUploader()
	if uploader == nil {
		// URL 解析失败时构造函数返回 nil，这里必须转成错误而不是解引用。
		return fmt.Errorf("webdav 上传器初始化失败（检查 webdav-url 配置）")
	}
	return uploader.Upload(yamlData, filename)
}

// ValiWebDAVConfig 验证WebDAV配置
func ValiWebDAVConfig() error {
	if config.GlobalConfig.WebDAVURL == "" {
		return fmt.Errorf("webdav URL未配置")
	}
	if config.GlobalConfig.WebDAVUsername == "" {
		return fmt.Errorf("webdav 用户名未配置")
	}
	if config.GlobalConfig.WebDAVPassword == "" {
		return fmt.Errorf("webdav 密码未配置")
	}
	return nil
}

// Upload 执行上传操作
func (w *WebDAVUploader) Upload(yamlData []byte, filename string) error {
	if err := w.validateInput(yamlData, filename); err != nil {
		return err
	}

	return w.uploadWithRetry(yamlData, filename)
}

// validateInput 验证输入参数
func (w *WebDAVUploader) validateInput(yamlData []byte, filename string) error {
	if len(yamlData) == 0 {
		return fmt.Errorf("yaml数据为空")
	}
	if filename == "" {
		return fmt.Errorf("文件名不能为空")
	}
	if w.baseURL == "" {
		return fmt.Errorf("webdav URL未配置")
	}
	return nil
}

// uploadWithRetry 带重试机制的上传
func (w *WebDAVUploader) uploadWithRetry(yamlData []byte, filename string) error {
	var lastErr error

	for attempt := range webdavMaxRetries {
		if err := w.doUpload(yamlData, filename); err != nil {
			lastErr = err
			slog.Error(fmt.Sprintf("webdav上传失败(尝试 %d/%d) %v", attempt+1, webdavMaxRetries, err))
			time.Sleep(webdavRetryDelay)
			continue
		}
		slog.Info("webdav上传成功", "filename", filename)
		return nil
	}

	return fmt.Errorf("webdav上传失败，已重试%d次: %w", webdavMaxRetries, lastErr)
}

// doUpload 执行单次上传
func (w *WebDAVUploader) doUpload(yamlData []byte, filename string) error {
	req, err := w.createRequest(yamlData, filename)
	if err != nil {
		return err
	}

	resp, err := w.client.Do(req)
	if err != nil {
		return fmt.Errorf("发送请求失败: %w", err)
	}
	defer resp.Body.Close()

	return w.checkResponse(resp)
}

// createRequest 创建HTTP请求
func (w *WebDAVUploader) createRequest(yamlData []byte, filename string) (*http.Request, error) {
	baseURL := w.baseURL
	if baseURL[len(baseURL)-1] != '/' {
		baseURL += "/"
	}

	url := baseURL + filename

	req, err := http.NewRequest("PUT", url, bytes.NewBuffer(yamlData))
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}

	req.SetBasicAuth(w.username, w.password)
	req.Header.Set("Content-Type", "application/x-yaml")
	return req, nil
}

// checkResponse 检查响应结果
func (w *WebDAVUploader) checkResponse(resp *http.Response) error {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return fmt.Errorf("读取响应失败(状态码: %d): %w", resp.StatusCode, err)
		}
		return fmt.Errorf("上传失败(状态码: %d): %s", resp.StatusCode, string(body))
	}
	return nil
}
