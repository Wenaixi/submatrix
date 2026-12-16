package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/metacubex/mihomo/common/convert"
)

var testURLs []string

// minPartialSpeedBytes 中途断开已读 ≥128KiB 直接按实测计速；
// &lt;128KiB 样本速度噪声大，换源重测一次仍失败才按 &gt;0 字节兜底（见 CheckSpeed）。
const minPartialSpeedBytes = 128 << 10

func init() {
	// fastSpeedTestURLs 由测试聚合脚本生成，可能为空（脚本未产出数据时会写成空数组）。
	// 此时回退到静态的 SpeedTestURLs，保证 "random" 语义在任何情况下都有可用 URL。
	if len(fastSpeedTestURLs) > 0 {
		testURLs = fastSpeedTestURLs
	} else {
		testURLs = SpeedTestURLs
	}
}

// networkLimitedReader 负责在读取 Body 时检查底层网络流量是否超限
type networkLimitedReader struct {
	reader      io.Reader
	getNetBytes func() uint64 // 获取底层原子计数
	startBytes  uint64        // 初始读数
	limit       uint64        // 限制阈值 (0为不限制)
}

func (r *networkLimitedReader) Read(p []byte) (int, error) {
	// 只有在限制启用且能获取底层流量时才进行拦截逻辑
	if r.limit > 0 && r.getNetBytes != nil {
		curr := r.getNetBytes()

		// 防御性处理：计数器回绕（极罕见）
		if curr < r.startBytes {
			r.startBytes = curr
		}

		readBytes := curr - r.startBytes

		// 检查是否已经超限
		if readBytes >= r.limit {
			return 0, io.EOF
		}

		// 截断 p 的长度，防止最后一次读取导致总流量大幅超出 limit
		// io.Copy 默认 buffer 是 32KB，如果不截断，可能会多读几十 KB
		remaining := r.limit - readBytes
		if uint64(len(p)) > remaining {
			p = p[:remaining]
		}
	}
	return r.reader.Read(p)
}

// CheckSpeed 执行下载测速
// speedURL/downloadTimeoutSec/downloadMB 来自组配置（组级字段参数化）
//
// 返回 (speed, traffic, err)。speedURL 为空时按配置语义「关闭测速」处理：
// 返回 (0, 0, nil)，由调用方结合 min-speed 判定——min-speed 为 0 时视为通过，
// 不再发出注定失败的请求（旧实现在此会构造空 URL 并必然失败，导致节点被误判死亡）。
func CheckSpeed(ctx context.Context, httpClient *http.Client, getNetBytes func() uint64, speedURL string, downloadTimeoutSec, downloadMB int) (speedKB int, netBytes int64, err error) {
	// 【修复 2026-12-01】panic 就地隔离，避免单个节点打挂整个 speed worker。
	//
	// 本函数会经 httpClient 向外部测速地址发起下载，底层的 mihomo 传输层
	// 直接吃节点字段（外部订阅源提供，不可信）。speed worker 的循环体没有
	// 函数级 recover（只有 goroutine 顶层那一层，捕获后 worker 就退出、
	// 剩余 job 再没人消费，aliveChan/speedChan 填满后整轮检测白跑）。
	//
	// 收在这一层：panic 判该节点测速失败（返回 err），worker 继续下一个。
	// 判失败而不是跳过：测不出速度就按 speed_fail 处理，与既有语义一致。
	defer func() {
		if r := recover(); r != nil {
			slog.Error("测速过程中 panic，该节点测速判失败", "panic", fmt.Sprint(r))
			speedKB, netBytes, err = 0, 0, fmt.Errorf("测速时 panic: %v", r)
		}
	}()

	// 确定测速 URL：只有配置值恰为 "random" 才走内置随机池。
	//
	// 旧实现用 strings.Contains 判子串：任何自定义测速地址只要含 "random"
	// 字样（如 https://cdn.example.com/random/10MB.bin）都会被静默替换成内置
	// 地址，用户不知道自己实际测的是哪个源，速度判据随之失真。
	// 等值判定并忽略大小写，兼顾 "Random"/"RANDOM" 的历史写法。
	url := strings.TrimSpace(speedURL)
	isRandom := strings.EqualFold(url, "random")
	if isRandom && len(testURLs) == 0 {
		// 随机池为空时保持「跳过测速」语义，不能把字面量 random 当 URL 发出去
		slog.Warn("测速随机池为空，跳过测速")
		return 0, 0, nil
	}
	if url == "" {
		slog.Debug("测速 URL 为空，跳过测速", "downloadMB", downloadMB)
		return 0, 0, nil
	}
	pick := func(exclude string) string {
		if !isRandom {
			return url
		}
		for tries := 0; tries < 8; tries++ {
			cand := testURLs[rand.IntN(len(testURLs))]
			if cand != exclude {
				return cand
			}
		}
		return testURLs[rand.IntN(len(testURLs))]
	}
	url = pick("")
	slog.Debug("使用的测速URL", "url", url)

	speedClient := *httpClient
	// 【修复 2026-11-12】不再把 Timeout 清零：保留 client 级 Timeout 作为最终兜底，
	// 防止 context 超时在个别代理/连接上传导失败时导致 io.Copy 永久阻塞（测试复现卡死）。
	timeout := time.Duration(downloadTimeoutSec) * time.Second
	if timeout > 0 {
		speedClient.Timeout = timeout
	} else {
		speedClient.Timeout = 30 * time.Second // 兜底 30s
	}

	// 下载需要根据配置文件设置较长的超时。
	// timeout 必须是已验证的正值：download-timeout 缺省为 0 时（OriginDefaultConfig 未设该字段），
	// 直接 WithTimeout(_, 0) 会让 ctx 立刻过期，所有节点都判 speed_fail，
	// 上面 client.Timeout 的 30s 兜底救不回来。
	ctxTimeout := timeout
	if ctxTimeout <= 0 {
		ctxTimeout = 30 * time.Second
	}
	// 超时取父子交集：父 ctx 无期限时退化为 ctxTimeout 上限；
	// 父 ctx 有更早 deadline 或被取消时，子 ctx 立即收敛。
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, ctxTimeout)
	defer cancel()

	// 换源重试：random 时失败换不同 URL 重测（至多 3 次、每次不同源），
	// 自定义单 URL 不换源（用户显式指定的源，换源会静默改变测速对象）。
	// 含非2xx/连接失败/零字节；全失败才返回最后一次错误。
	// 阈值取舍：duration 含 0.1s 下限，小字节样本下速度噪声大，故保留
	// 128KiB 门槛——中途断开已读 ≥128KiB 直接计速，<128KiB 换源重测
	// 一次仍失败才判失败。100KB 后 reset 的回归样本走换源路径，
	// 无第二源时按「>0字节按实测计速」兜底返回，兼顾两条口径。
	attempts := 1
	if isRandom {
		attempts = 3
	}
	tried := map[string]bool{url: true}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			next := pick(url)
			for i := 0; i < 8 && tried[next]; i++ {
				next = pick(url)
			}
			url = next
			tried[url] = true
		}
		speedKB, netBytes, lastErr = speedOnce(ctx, speedClient, getNetBytes, url, downloadMB)
		if lastErr == nil {
			return speedKB, netBytes, nil
		}
		if speedKB > 0 {
			// <128KiB 但非零的部分计速不完整，换源重测；无更多源时兜底返回部分结果。
			if attempt == attempts-1 {
				return speedKB, netBytes, nil
			}
			continue
		}
	}
	if lastErr != nil {
		return 0, 0, lastErr
	}
	return 0, 0, fmt.Errorf("测速失败")
}

// speedOnce 执行一次单源下载并按实测 duration 计速（>0 字节即返回速度）。
// duration <=0 或极小值时按 Now 差兜底：time.Since 已保证非负，
// 0.1s 下限防除零噪声（小字节/极快完成时速度偏低，宁低勿高）。
func speedOnce(ctx context.Context, speedClient http.Client, getNetBytes func() uint64, url string, downloadMB int) (int, int64, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return 0, 0, err
	}

	// 设置请求头
	req.Header.Set("User-Agent", convert.RandUserAgent())
	req.Header.Set("Cache-Control", "no-cache")

	// 准备读取器,将起始时间和起始流量的记录移到 Do(req) 之前
	var startNetBytes uint64
	if getNetBytes != nil {
		startNetBytes = getNetBytes()
	}
	startTime := time.Now()

	// 发起请求 (此时开始发生 TCP/TLS 握手)
	resp, err := speedClient.Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, 0, fmt.Errorf("http status %d", resp.StatusCode)
	}

	var limit uint64
	if downloadMB > 0 {
		limit = uint64(downloadMB) * 1024 * 1024
	}

	// 全局限速在 countingConn 层（check.go Bucket.Load().Wait），本函数不另设桶。
	// 原上限只在 getNetBytes!=nil 时才在 networkLimitedReader 内生效；
	// getNetBytes 为 nil 时会无限读到超时为止。这里当 downloadMB>0 时无条件再挂一层 LimitReader 兜底。
	limitedReader := &networkLimitedReader{
		reader:      resp.Body,
		getNetBytes: getNetBytes,
		startBytes:  startNetBytes,
		limit:       limit,
	}
	readSource := io.Reader(limitedReader)
	if limit > 0 {
		readSource = io.LimitReader(readSource, int64(limit))
	}

	// 执行下载读取 (io.Copy)
	// copiedBytes，以便在 getNetBytes 失败时兜底
	copiedBytes, err := io.Copy(io.Discard, readSource)

	// 如果错误是“超时”或“EOF”，这是测速的正常结束状态，不应视为 Failure。
	// 使用 errors.Is 处理嵌套错误：网络超时抛出的错误通常是被包装过的。
	//
	// 另外：中途连接重置（ECONNRESET / unexpected EOF）时 io.Copy 也会返回错误，
	// 但已经读到的字节是真实的。旧实现整体丢弃，让「速率很高但连接被断」的快节点
	// 被判 speed_fail/slow 丢掉。改为按已读字节计速，只有「一点都没读到」才算失败。
	readPartial := false
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		if copiedBytes <= 0 {
			return 0, 0, err
		}
		// &lt;128KiB 小样本：速度噪声大，标记 partial 交由上层换源重测；
		// 无第二源/最后一试时上层按 &gt;0 字节实测兜底返回，不再整弃。
		readPartial = copiedBytes < int64(minPartialSpeedBytes)
		slog.Debug("测速中途断开，按已读字节计速", "readErr", err, "bytes", copiedBytes, "partial_below_threshold", readPartial)
	}

	// 计算耗时
	duration := time.Since(startTime).Seconds()
	if duration < 0.1 {
		duration = 0.1 // 防止除零
	}

	// 计算总流量
	var totalBytes int64
	useNetBytes := false

	// 尝试使用网络层流量（包含 Header、TLS握手、TCP重传等真实流量）
	if getNetBytes != nil {
		curr := getNetBytes()
		if curr >= startNetBytes {
			totalBytes = int64(curr - startNetBytes)
			useNetBytes = true
		}
	}

	// 兜底逻辑：如果无法获取网络层流量，或计算异常，回退到应用层流量
	if !useNetBytes || totalBytes <= 0 {
		totalBytes = copiedBytes
	}

	if totalBytes <= 0 {
		// 即使超时也应该有一点数据，如果完全没数据则报错
		return 0, 0, fmt.Errorf("no bytes transfer")
	}

	// 计算速度 (KB/s)
	speed := int(float64(totalBytes) / 1024.0 / duration)

	slog.Debug("测速完成",
		"speed_KB_s", speed,
		"duration_s", strconv.FormatFloat(duration, 'f', 2, 64),
		"bytes", totalBytes,
		"use_net_bytes", useNetBytes,
	)

	if readPartial {
		// 小字节 partial：把速度随错误一并带回，由 CheckSpeed 决定换源
		// 还是兜底返回（err 非 nil 但 speed&gt;0 表示「有部分结果待确认」）。
		return speed, totalBytes, fmt.Errorf("partial speed below threshold: %d bytes", copiedBytes)
	}
	return speed, totalBytes, nil
}
