package platform

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/metacubex/mihomo/common/convert"
)

var testURLs []string

// minPartialSpeedBytes 中途断开已读 ≥128KiB 直接按实测计速；
// &lt;128KiB 样本速度噪声大，换源重测一次仍失败才按 &gt;0 字节兜底（见 CheckSpeed）。
const minPartialSpeedBytes = 128 << 10

// minUsablePartialBytes 是可接受的最小样本下限。
// 低于此值的 partial/小样本（超时前只收到几 KB、连接秒断）按 0.1s 底噪算速会
// 虚高过 min-speed，直接判失败换源；64KB~128KiB 仍走 partial 兜底，
// 以兼容上轮「100KB reset 不判死」的既有语义。
const minUsablePartialBytes = 64 << 10

// minCompleteSpeedBytes 是完整 EOF 也必须达到的最小正文长度。
// 完整下载只有几个字节时（占位文件、空壳响应），耗时分母被 0.1s 下限兜住，
// 算出的速度纯属噪声；min-speed=0 时更会被直接判成功，既不换源也不丢节点。
// 低于 1KiB 无法计算可信速度，一律按失败处理以触发换源。
const minCompleteSpeedBytes = 1 << 10

// speedSniffBytes 正文嗅探读取前缀长度：Content-Type 谎报 text/plain 时
// 靠正文开头识别 HTML 劫持页。
//
// 512B 与 speedBodyLooksHTML 的行首锚定（^）都是刻意的权衡（P4）：
// 劫持页的标记必然出现在正文开头，读更多只是多耗流量；锚定行首则避免
// 把二进制数据中间偶然出现的 "<" 误判成 HTML。两者都不改。
const speedSniffBytes = 512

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

// redactSpeedURL 去掉测速地址里的查询串与 userinfo 后再写日志。
// 自建测速地址形如 .../speedtest?bytes=...&token=<AUTH_TOKEN>（见 docs-site 的
// Speedtest.md），token 是凭据，debug 日志同样不能明文落盘。
// 与 proxy 包 stripQuery 同一口径（那边未导出，且 platform 不应反向依赖 proxy）：
// 清 query、清 userinfo；解析失败时截断 query，含 @ 则绝不原样返回。
func redactSpeedURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if idx := strings.IndexByte(raw, '?'); idx >= 0 {
			raw = raw[:idx]
		}
		if strings.Contains(raw, "@") {
			return "invalid-url"
		}
		return raw
	}
	u.RawQuery = ""
	u.User = nil
	return u.Redacted()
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
	// pick 排除全部已试 URL 集合；池=1 时只试一次（调用方据 tried 决定停）。
	pick := func(tried map[string]bool) string {
		if !isRandom {
			return url
		}
		for tries := 0; tries < 8; tries++ {
			cand := testURLs[rand.IntN(len(testURLs))]
			if !tried[cand] {
				return cand
			}
		}
		for _, cand := range testURLs {
			if !tried[cand] {
				return cand
			}
		}
		return ""
	}
	url = pick(nil)
	slog.Debug("使用的测速URL", "url", redactSpeedURL(url))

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
	// timeout 必须是已验证的正值：调用方传入 0 时，
	// 直接 WithTimeout(_, 0) 会让 ctx 立刻过期，所有节点都判 speed_fail，
	// 上面 client.Timeout 的 30s 兜底救不回来。
	ctxTimeout := timeout
	if ctxTimeout <= 0 {
		ctxTimeout = 30 * time.Second
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// attempts 提前算：池=1 时只试一次。
	attempts := 1
	if isRandom {
		attempts = 3
		if attempts > len(testURLs) {
			attempts = len(testURLs)
		}
		if attempts <= 0 {
			attempts = 1
		}
	}
	// 预算不均分：首试拿满 ctxTimeout，后续 attempt 只能使用总预算的剩余时间。
	// 旧实现按 attempts 均分会把首试压到 1/3，慢但可用的源（5s 预算下需要 2s）
	// 被提前掐断；总预算仍由同一个 budgetCtx 封顶，不膨胀 attempts 倍。
	budgetCtx, cancelBudget := context.WithTimeout(ctx, ctxTimeout)
	defer cancelBudget()
	// 换源重试：random 时失败换不同 URL 重测，自定义单 URL 不换源。
	// <128KiB 规则：中途断开已读 ≥128KiB 直接按实测计速；<128KiB 样本
	// 速度噪声大，标记 partial 换源重测；无更多源/最后一试仍有 >0 字节
	// 则按已得最佳 partial 计速，不整弃（见下方 best 兜底）。
	tried := map[string]bool{url: true}
	var lastErr error
	var bestSpeed int
	var bestBytes int64
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if budgetCtx.Err() != nil {
				break
			}
			next := pick(tried)
			if next == "" {
				break
			}
			url = next
			tried[url] = true
		}
		kb, nb, err := speedOnce(budgetCtx, speedClient, getNetBytes, url, downloadMB)
		lastErr = err
		if err == nil {
			return kb, nb, nil
		}
		// 保留跨 attempt 最佳 partial：后续全零/失败时返回已得最佳而非丢弃。
		if kb > 0 && kb > bestSpeed {
			bestSpeed, bestBytes = kb, nb
		}
		if kb > 0 {
			if attempt == attempts-1 {
				// 末次 partial 同样返回跨源最佳：kb 已并入 bestSpeed，
				// 直接返回 kb 会在末次更慢时低报，与上方 best 兜底注释矛盾。
				return bestSpeed, bestBytes, nil
			}
			continue
		}
		if attempt == attempts-1 && bestSpeed > 0 {
			return bestSpeed, bestBytes, nil
		}
	}
	if bestSpeed > 0 {
		return bestSpeed, bestBytes, nil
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
	// 2xx 响应拒 text/html 正文劫持（劫持/提示页常以 html 冒充数据）：
	// 直接失败换源，不计速。
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
		return 0, 0, fmt.Errorf("text/html hijack response")
	}
	// 正文嗅探：Content-Type 可能谎报 text/plain，读前缀 512B 识别 HTML 劫持页。
	// 用 bufio.Reader 保留已窥探字节供后续计速，不会丢失流量。
	br := bufio.NewReaderSize(resp.Body, 1024)
	peek, peekErr := br.Peek(speedSniffBytes)
	if len(peek) > 0 && speedBodyLooksHTML(peek) {
		return 0, 0, fmt.Errorf("html body hijack response")
	}
	if len(peek) == 0 && peekErr != nil && !errors.Is(peekErr, io.EOF) {
		return 0, 0, peekErr
	}

	var limit uint64
	if downloadMB > 0 {
		limit = uint64(downloadMB) * 1024 * 1024
	}

	// 全局限速在 countingConn 层（check.go Bucket.Load().Wait），本函数不另设桶。
	// 原上限只在 getNetBytes!=nil 时才在 networkLimitedReader 内生效；
	// getNetBytes 为 nil 时会无限读到超时为止。这里当 downloadMB>0 时无条件再挂一层 LimitReader 兜底。
	limitedReader := &networkLimitedReader{
		reader:      br,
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
	incomplete := false
	if err != nil && !errors.Is(err, io.EOF) {
		if copiedBytes <= 0 {
			return 0, 0, err
		}
		incomplete = true
		slog.Debug("测速中途断开，按已读字节计速", "readErr", err, "bytes", copiedBytes)
	}
	// 完成态也必须有正文下限：200 空体（copiedBytes==0）时网络层计数只含
	// 握手与响应头，拿它当分子会把「什么都没下到」吹成高速。此处直接判失败。
	if copiedBytes <= 0 {
		return 0, 0, fmt.Errorf("no body bytes read")
	}
	// 完整 EOF 的小正文同样不可信：7B 占位文件配上 4096 网络字节，
	// 0.1s 下限会把速度算成 0 并当成功返回，min-speed=0 时既不换源也不丢节点。
	// 低于 minCompleteSpeedBytes 直接判失败，交给上层换源。
	if !incomplete && copiedBytes < int64(minCompleteSpeedBytes) {
		return 0, 0, fmt.Errorf("speed sample too small: %d bytes", copiedBytes)
	}
	// 只有未完成的 partial 才按样本大小区分处理：
	// - <64KiB 的断流/超时样本直接失败，避免虚高过 min-speed；
	// - 64KB~128KiB partial 标记后交上层换源，无其他源时保留兜底（兼容 100KB reset）；
	// - 完整 EOF 的小文件（<128KiB）照常按实测计速放行，不算 partial。
	readPartial := false
	if incomplete {
		if copiedBytes < int64(minUsablePartialBytes) {
			return 0, 0, fmt.Errorf("speed partial sample too small: %d bytes", copiedBytes)
		}
		if copiedBytes < int64(minPartialSpeedBytes) {
			readPartial = true
			slog.Debug("部分测速样本低于 128KiB，标记 partial", "bytes", copiedBytes)
		}
	}

	// 计算耗时
	duration := time.Since(startTime).Seconds()
	if duration < 0.1 {
		duration = 0.1 // 防止除零
	}

	// 计算总流量
	var totalBytes int64
	useNetBytes := false

	// 尝试使用网络层流量（包含 Header、TLS握手、TCP重传等真实流量）。
	// 仅当正文样本 ≥64KiB 时才允许：小样本下握手与响应头的固定开销
	// 足以把速度放大一个数量级（空体时更是纯开销），此时只能用正文字节。
	if getNetBytes != nil && copiedBytes >= int64(minUsablePartialBytes) {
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

// reSpeedHTMLPrefix 命中标记语言形态的正文开头：`<` 后可带空白，随后是字母
// （任意标签）、`!`（doctype/注释）、`/`（闭合标签）或 `?`（XML 声明）。
// 不枚举标签名，meta refresh/iframe/script/title/<?xml/<!-- 一并命中。
var reSpeedHTMLPrefix = regexp.MustCompile(`^<\s*[a-z!/?]`)

// speedBodyLooksHTML 判断下载前缀是否像 HTML 劫持页。
func speedBodyLooksHTML(b []byte) bool {
	// U+FEFF 一并作为可裁剪前缀：BOM 与空白可能任意先后出现。
	s := strings.ToLower(strings.TrimLeft(string(b), " \t\r\n\x00\uFEFF"))
	return reSpeedHTMLPrefix.MatchString(s)
}

// speedAggRow 是单条测速 URL 的聚合结果，生成路径与测试共用同一实现。
type speedAggRow struct {
	URL    string
	Avg    float64
	Min    float64
	Max    float64
	Count  int
	Errors int
	Note   string
}

// aggregateSpeedFiles 读入 speed_results CSV，按 URL 聚合速度样本并算 avg/min/max。
// 无有效速度样本（speed>0）的 URL（纯错误行）被丢弃，结果按 Avg 降序。
func aggregateSpeedFiles(paths []string) ([]speedAggRow, error) {
	type agg struct {
		speeds []float64
		errors int
		note   string
	}
	m := map[string]*agg{}
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		recs, rerr := csv.NewReader(f).ReadAll()
		cerr := f.Close()
		if rerr != nil {
			return nil, rerr
		}
		if cerr != nil {
			return nil, cerr
		}
		for i := 1; i < len(recs); i++ {
			rec := recs[i]
			if len(rec) < 5 {
				continue
			}
			a := m[rec[1]]
			if a == nil {
				a = &agg{}
				m[rec[1]] = a
			}
			if sp, _ := strconv.ParseFloat(rec[2], 64); sp > 0 {
				a.speeds = append(a.speeds, sp)
			}
			if rec[3] != "" {
				a.errors++
			}
			if a.note == "" && rec[4] != "" {
				a.note = rec[4]
			}
		}
	}
	var rows []speedAggRow
	for url, a := range m {
		if len(a.speeds) == 0 {
			continue
		}
		minVal, maxVal, sum := a.speeds[0], a.speeds[0], 0.0
		for _, v := range a.speeds {
			if v < minVal {
				minVal = v
			}
			if v > maxVal {
				maxVal = v
			}
			sum += v
		}
		rows = append(rows, speedAggRow{URL: url, Avg: sum / float64(len(a.speeds)), Min: minVal, Max: maxVal, Count: len(a.speeds), Errors: a.errors, Note: a.note})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Avg > rows[j].Avg })
	return rows, nil
}

// selectCuratedSpeedURLs 从聚合结果挑精选测速 URL：Avg>=threshold、错误率<50%、不含 placeholder 标记，按 Avg 降序。
func selectCuratedSpeedURLs(rows []speedAggRow, threshold float64) []speedAggRow {
	var selected []speedAggRow
	for _, r := range rows {
		total := r.Count + r.Errors
		if total == 0 || r.Avg < threshold {
			continue
		}
		if float64(r.Errors)/float64(total) >= 0.5 {
			continue
		}
		if strings.Contains(strings.ToLower(r.Note), "contains-latest") {
			continue
		}
		selected = append(selected, r)
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Avg > selected[j].Avg })
	return selected
}

// writeSpeedFilterCSVs 写出 fast/slow/all 三份分类 CSV：fast 为 Avg>=threshold，all 额外带 category 列。
func writeSpeedFilterCSVs(outDir string, rows []speedAggRow, threshold float64) error {
	writeOne := func(name string, classified bool, keep func(speedAggRow) bool) error {
		f, err := os.Create(filepath.Join(outDir, name))
		if err != nil {
			return err
		}
		defer f.Close()
		w := csv.NewWriter(f)
		header := []string{"url", "avg_kb_s", "min_kb_s", "max_kb_s", "samples", "errors"}
		if classified {
			header = append(header, "category")
		}
		_ = w.Write(header)
		for _, r := range rows {
			if !keep(r) {
				continue
			}
			rec := []string{r.URL, fmt.Sprintf("%.2f", r.Avg), fmt.Sprintf("%.2f", r.Min), fmt.Sprintf("%.2f", r.Max), fmt.Sprintf("%d", r.Count), fmt.Sprintf("%d", r.Errors)}
			if classified {
				cat := "slow"
				if r.Avg >= threshold {
					cat = "fast"
				}
				rec = append(rec, cat)
			}
			_ = w.Write(rec)
		}
		w.Flush()
		return w.Error()
	}
	if err := writeOne("speed_filter_fast.csv", false, func(r speedAggRow) bool { return r.Avg >= threshold }); err != nil {
		return err
	}
	if err := writeOne("speed_filter_slow.csv", false, func(r speedAggRow) bool { return r.Avg < threshold }); err != nil {
		return err
	}
	return writeOne("speed_filter_all.csv", true, func(speedAggRow) bool { return true })
}
