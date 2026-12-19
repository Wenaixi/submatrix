package utils

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-json"

	"github.com/Wenaixi/submatrix/config"
)

// 三档超时 + 总预算。
//
// 数值依据：GET /version 是 mihomo 的常量返回，10 秒足够；GET /providers/proxies
// 要序列化全部 provider，15 秒；PUT 会让 mihomo 重拉整个订阅，大订阅常见 30 秒以上，
// 给 60 秒；整次更新 180 秒封顶，超了就让剩余 provider 等下一轮，
// 不让 app 的组循环陪着一个黑洞地址一起停摆。
//
// 不做成配置项：这是「防冻住」的内部保护，不是用户语义。
// 用户可调的是 mihomo-api-url 本身；再加一个超时键只会放大配置面，
// 而调大了只会让卡死的时间更久，没有收益。
var (
	versionTimeout     = 10 * time.Second
	providersTimeout   = 15 * time.Second
	providerPutTimeout = 60 * time.Second
	updateSubsBudget   = 180 * time.Second
)

// maxAPIResponseBytes 是 mihomo 本机 API 响应体上限（10MB，声明为变量便于测试縮小）。
var maxAPIResponseBytes int64 = 10 << 20

// 定义通用的 HTTP 客户端接口
type httpClient interface {
	Do(req *http.Request) (*http.Response, error)
}

// API 响应的结构体
type versionResponse struct {
	Version string `json:"version"`
}

type providersResponse struct {
	Providers map[string]struct {
		VehicleType string `json:"vehicleType"`
	} `json:"providers"`
}

// newAPIClient 构造带完整超时链的客户端。
//
// 不用 http.DefaultClient：它的 Timeout 是 0，DefaultTransport 的
// ResponseHeaderTimeout 也是 0，只有拨号阶段有 30 秒上界。
// 于是「TCP 建好但对端不回响应」这种半开连接能永久挂住调用方 ——
// 而半开比直接拒绝更常见，且不会触发任何 error 分支。
func newAPIClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
			IdleConnTimeout:       30 * time.Second,
		},
	}
}

// makeRequest 处理通用的 HTTP 请求逻辑。
// ctx 由调用方按「这一步允许花多久」给出，没有 context.Background() 兜底。
func makeRequest(ctx context.Context, client httpClient, method, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+config.GlobalConfig.MihomoAPISecret)

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("执行请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNoContent {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			return nil, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil, fmt.Errorf("API 返回非 200 状态码: %d", resp.StatusCode)
	}

	// 响应体上限 10MB：/version 与 /providers/proxies 都是小 JSON，10MB 已是数量级余量，
	// 与既有日志轮转等本地量级一致；运维自配回环 API 低危，此处防失控对端撑爆内存。
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取响应体失败: %w", err)
	}
	if int64(len(body)) > maxAPIResponseBytes {
		return nil, fmt.Errorf("API 响应体超出上限 %d 字节", maxAPIResponseBytes)
	}

	return body, nil
}

// NewUpdateSubsContext 建整轮共享的更新预算 context。
//
// 组循环外建一次、整轮共用：每组调用都计入同一份 180 秒预算，
// 而不是每组各起一份预算把总等待放大到「组数 × 180 秒」。
func NewUpdateSubsContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), updateSubsBudget)
}

// UpdateSubs 通知 mihomo 重拉订阅。
//
// 返回值用于区分「真的更新了」与「远端没响应」：调用方（app 的组循环）
// 目前只关心别卡住，所以忽略返回值也不影响编译，但失败不再被吞成 nil。
func UpdateSubs() error {
	return UpdateSubsWithContext(context.Background())
}

// UpdateSubsWithContext 用调用方给的整轮预算 context 通知 mihomo 重拉订阅。
// 内部再套 updateSubsBudget 封顶无父 deadline 的调用，
// 父 context 已带 deadline 时取更早者。
func UpdateSubsWithContext(parent context.Context) error {
	if parent == nil {
		parent = context.Background()
	}
	if config.GlobalConfig.MihomoAPIURL == "" {
		return nil
	}

	ctx, cancel := context.WithTimeout(parent, updateSubsBudget)
	defer cancel()

	client := newAPIClient(providerPutTimeout)

	versionCtx, versionCancel := context.WithTimeout(ctx, versionTimeout)
	version, err := getVersion(versionCtx, client)
	versionCancel()
	if err != nil {
		slog.Error("获取版本失败", "error", err)
		return err
	}

	slog.Info("当前Mihomo版本", "version", version)

	namesCtx, namesCancel := context.WithTimeout(ctx, providersTimeout)
	names, err := getNeedUpdateNames(namesCtx, client)
	namesCancel()
	if err != nil {
		slog.Error("获取需要更新的订阅失败", "error", err)
		return err
	}

	if err := updateSubs(ctx, client, names); err != nil {
		slog.Error("更新订阅失败", "error", err)
		return err
	}
	slog.Info("订阅更新完成")
	return nil
}

func getVersion(ctx context.Context, client httpClient) (string, error) {
	url := config.GlobalConfig.MihomoAPIURL + "/version"
	body, err := makeRequest(ctx, client, http.MethodGet, url)
	if err != nil {
		return "", err
	}

	var version versionResponse
	if err := json.Unmarshal(body, &version); err != nil {
		return "", fmt.Errorf("解析版本信息失败: %w", err)
	}
	return version.Version, nil
}

func getNeedUpdateNames(ctx context.Context, client httpClient) ([]string, error) {
	url := config.GlobalConfig.MihomoAPIURL + "/providers/proxies"
	body, err := makeRequest(ctx, client, http.MethodGet, url)
	if err != nil {
		return nil, err
	}

	var response providersResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("解析提供者信息失败: %w", err)
	}

	var names []string
	for name, provider := range response.Providers {
		if provider.VehicleType == "HTTP" {
			names = append(names, name)
		}
	}
	// map 遍历顺序随机：固定排序让更新顺序与错误输出可复现。
	sort.Strings(names)
	return names, nil
}

func updateSubs(ctx context.Context, client httpClient, names []string) error {
	if len(names) == 0 {
		return nil
	}

	ok := 0
	failed := 0
	var errList []error
	// 截断统一出口：循环顶部与「请求期间预算耗尽」两处共用同一份计数与措辞。
	truncated := func(unprocessed int) error {
		slog.Warn("订阅更新超出总预算，停止剩余 provider", "已完成", ok, "失败", failed, "未处理", unprocessed, "总数", len(names))
		allErrs := append(append([]error{}, errList...), fmt.Errorf("总预算耗尽: %w", ctx.Err()))
		return fmt.Errorf("订阅更新预算截断：成功 %d/%d，失败 %d，未处理 %d: %w",
			ok, len(names), failed, unprocessed, errors.Join(allErrs...))
	}
	for i, name := range names {
		if ctx.Err() != nil {
			return truncated(len(names) - i)
		}

		putCtx, cancel := context.WithTimeout(ctx, providerPutTimeout)
		// mihomo 按路径分段解析 provider 名，名含 "/" 时整串 PathEscape 会把
		// 段分隔符也编成 %2F，服务端解码后匹配不到 provider；逐段转义只编码段内特殊字符。
		segments := strings.Split(name, "/")
		for j, seg := range segments {
			segments[j] = url.PathEscape(seg)
		}
		url := config.GlobalConfig.MihomoAPIURL + "/providers/proxies/" + strings.Join(segments, "/")
		_, err := makeRequest(putCtx, client, http.MethodPut, url)
		cancel()
		if err != nil {
			// 失败时不要继续打印「成功」：成对的「失败 + 成功」日志会误导排障
			slog.Error("更新订阅失败", "name", name, "error", err)
			failed++
			errList = append(errList, fmt.Errorf("%s: %w", name, err))
			// 预算在本次请求期间耗尽时，循环顶部的检查不会再执行；
			// 必须在这里报告截断，否则只会退化成一条不提预算的部分失败。
			if ctx.Err() != nil {
				return truncated(len(names) - i - 1)
			}
			continue
		}
		ok++
		slog.Info("成功更新订阅:", "name", name)
	}

	slog.Info("订阅更新结果", "成功", ok, "失败", failed, "总数", len(names))
	// 所有 provider 失败都用 errors.Join 汇总，不只保留最后一条。
	if failed > 0 {
		return fmt.Errorf("订阅更新部分失败：成功 %d/%d，失败 %d: %w",
			ok, len(names), failed, errors.Join(errList...))
	}
	return nil
}
