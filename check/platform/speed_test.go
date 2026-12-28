package platform

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/juju/ratelimit"
)

type speedResult struct {
	URL     string
	SpeedKB float64
	Err     error
	Note    string
}

// TestCheckSpeedConcurrently 测试下载链接并输出结果文件
func TestCheckSpeedConcurrently(t *testing.T) {
	requireNetwork(t)
	// Limit each download to 20MB to keep test quick and cheap
	const limitBytes = int64(20 * 1024 * 1024)

	// Concurrency limiter to avoid spawning 100+ downloads at once
	const maxConcurrent = 32
	sem := make(chan struct{}, maxConcurrent)

	// 下载超时已改为组级配置，测试里固定 10s 保持轻量。
	const tmo = 10 * time.Second
	client := &http.Client{Timeout: tmo}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		list []speedResult
	)

	for _, raw := range SpeedTestURLs {
		url := raw
		wg.Add(1)
		go func(url string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			req, err := http.NewRequest("GET", url, nil)
			if err != nil {
				mu.Lock()
				list = append(list, speedResult{URL: url, Err: fmt.Errorf("create request: %w", err)})
				mu.Unlock()
				return
			}

			start := time.Now()
			resp, err := client.Do(req)
			if err != nil {
				mu.Lock()
				list = append(list, speedResult{URL: url, Err: fmt.Errorf("download: %w", err)})
				mu.Unlock()
				return
			}
			defer resp.Body.Close()

			// 非 2xx 状态直接判失败，避免读取错误页
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				mu.Lock()
				list = append(list, speedResult{URL: url, Err: fmt.Errorf("http status: %d", resp.StatusCode)})
				mu.Unlock()
				return
			}

			// No rate limit for testing, so use a large bucket
			bucket := ratelimit.NewBucket(time.Second, 1024*1024*1024) // 1GB/s
			bytes, copyErr := io.Copy(io.Discard, io.LimitReader(ratelimit.Reader(resp.Body, bucket), limitBytes))

			d := time.Since(start)
			if d <= 0 {
				d = time.Millisecond
			}
			speedKB := float64(bytes) / d.Seconds() / 1024

			if copyErr != nil {
				// 若命中读取上限（LimitReader），EOF 视为正常
				hitLimit := bytes >= limitBytes
				isTimeout := errors.Is(copyErr, context.DeadlineExceeded)
				if ne, ok := copyErr.(net.Error); ok && ne.Timeout() {
					isTimeout = true
				}
				// 已读取部分数据，且达到配置超时或确认为超时错误 -> 视为预期内，不记错误
				if hitLimit || (bytes > 0 && ((tmo > 0 && d >= tmo) || isTimeout)) {
					err = nil
				} else {
					err = fmt.Errorf("read: %w", copyErr)
				}
			}

			note := ""
			low := strings.ToLower(url)
			if strings.Contains(low, "/latest/") || strings.Contains(low, "-latest") || strings.Contains(low, "current") || strings.Contains(low, "-current") || strings.Contains(low, "-stable") || strings.Contains(low, "/stable/") {
				note = "contains-latest"
			}

			mu.Lock()
			list = append(list, speedResult{URL: url, SpeedKB: speedKB, Err: err, Note: note})
			mu.Unlock()
		}(url)
	}

	wg.Wait()

	// 每个 URL 恰好产出一条结果（所有分支都 append 且 wg.Wait 已收敛）。
	// 数量不等说明有下载路径漏了结果，不能静默通过。
	if len(list) != len(SpeedTestURLs) {
		t.Errorf("测速结果数 %d 与 URL 数 %d 不一致", len(list), len(SpeedTestURLs))
	}
	// 至少一条成功才算通过：全部失败时旧版本零断言照样通过。
	// 单条失败只记日志，外网波动不应让整条测试假红。
	okCount := 0
	for _, r := range list {
		if r.Err == nil {
			okCount++
			continue
		}
		t.Logf("测速失败 %s: %v", r.URL, r.Err)
	}
	if okCount == 0 {
		t.Errorf("全部 %d 条测速 URL 均下载失败", len(list))
	}

	// Sort by speed (desc), putting errors at the bottom
	sort.SliceStable(list, func(i, j int) bool {
		if (list[i].Err != nil) != (list[j].Err != nil) {
			// No-error first
			return list[j].Err != nil
		}
		return list[i].SpeedKB > list[j].SpeedKB
	})

	// Print ranked results
	fmt.Println("=== Ranked download speeds (KB/s) ===")
	for idx, r := range list {
		if r.Err == nil {
			fmt.Printf("%3d. %.2f KB/s  %s\n", idx+1, r.SpeedKB, r.URL)
		}
	}

	// Print errors clearly
	fmt.Println("\n=== Errors ===")
	for _, r := range list {
		if r.Err != nil {
			fmt.Printf("ERR: %s\n  -> %v\n", r.URL, r.Err)
		}
	}

	// Print URLs that contain placeholder-like markers
	fmt.Println("\n=== Needs version pinning (contains 'latest/current/stable') ===")
	for _, r := range list {
		if r.Note == "contains-latest" {
			fmt.Printf("PIN?: %s\n", r.URL)
		}
	}

	// 写 CSV 需要显式门控：默认走 t.TempDir()，只有人工需要审阅结果时才写仓库。
	// 此前无条件写 test_output，每跑一次 go test 就在工作目录留下一份未跟踪文件。
	outDir := ""
	if os.Getenv("SPEED_TEST_WRITE_CSV") == "1" {
		outDir = "test_output"
	} else {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Logf("failed to create test_output dir: %v", err)
	}
	suffix := time.Now().Format("20060102_150405")
	csvPath := filepath.Join(outDir, fmt.Sprintf("speed_results_%s.csv", suffix))
	f, err := os.Create(csvPath)
	if err != nil {
		t.Logf("failed to create CSV: %v", err)
		return
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{"rank", "url", "speed_kb_s", "error", "placeholder_flag"})
	rank := 1
	for _, r := range list {
		errStr := ""
		if r.Err != nil {
			errStr = r.Err.Error()
		}
		_ = w.Write([]string{
			fmt.Sprintf("%d", rank),
			r.URL,
			fmt.Sprintf("%.2f", r.SpeedKB),
			errStr,
			r.Note,
		})
		rank++
	}
	w.Flush()
	if err := w.Error(); err != nil {
		t.Logf("failed to write CSV: %v", err)
	} else {
		fmt.Printf("\nCSV 已生成: %s\n", csvPath)
	}
}

// TestAggregateSpeedResults 聚合 test_output 下的 speed_results*.csv
// 生成三类导出：
// - speed_filter_fast.csv  (Avg >= threshold)
// - speed_filter_slow.csv  (Avg <  threshold)
// - speed_filter_all.csv   (全量并带有 fast/slow 分类)
func TestAggregateSpeedResults(t *testing.T) {
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outDir, "speed_results_20260101.csv"), []byte("rank,url,speed_kb_s,error,placeholder_flag\n1,https://fast.example.com/a.bin,2048,, \n2,https://fast.example.com/a.bin,2048,,\n3,https://slow.example.com/b.bin,300,,\n4,https://slow.example.com/b.bin,100,timeout,\n5,https://err.example.com/c.bin,0,timeout,\n6,https://higherr.example.com/d.bin,4096,timeout,\n7,https://higherr.example.com/d.bin,4096,timeout,\n8,https://pin.example.com/e.bin,3072,,\n9,https://pin.example.com/e.bin,3072,,contains-latest"), 0o644); err != nil {
		t.Fatal(err)
	}
	var files []string
	if err := filepath.WalkDir(outDir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(d.Name()) == ".csv" && strings.HasPrefix(d.Name(), "speed_results_") {
			files = append(files, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("合成 CSV 未找到，聚合无输入")
	}

	rows, err := aggregateSpeedFiles(files)
	if err != nil {
		t.Fatalf("aggregate: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("rows=%v，期望 fast/higherr/pin/slow 四行（err-only 行应被丢弃）", rows)
	}
	// 聚合数值必须精确（按 Avg 降序）：fast=2048；higherr=4096,errors=2；pin=3072,note=contains-latest；slow 大值在前 min 取后值 100
	if rows[0].URL != "https://higherr.example.com/d.bin" || rows[0].Avg != 4096 || rows[0].Min != 4096 || rows[0].Max != 4096 || rows[0].Count != 2 || rows[0].Errors != 2 {
		t.Errorf("higherr 聚合错误（错误率须 100%%）: %+v", rows[0])
	}
	if rows[1].URL != "https://pin.example.com/e.bin" || rows[1].Avg != 3072 || rows[1].Count != 2 || rows[1].Errors != 0 || rows[1].Note != "contains-latest" {
		t.Errorf("pin 聚合错误（note 须 contains-latest）: %+v", rows[1])
	}
	if rows[2].URL != "https://fast.example.com/a.bin" || rows[2].Avg != 2048 || rows[2].Min != 2048 || rows[2].Max != 2048 || rows[2].Count != 2 || rows[2].Errors != 0 {
		t.Errorf("fast 聚合错误: %+v", rows[2])
	}
	if rows[3].URL != "https://slow.example.com/b.bin" || rows[3].Avg != 200 || rows[3].Min != 100 || rows[3].Max != 300 || rows[3].Count != 2 || rows[3].Errors != 1 {
		t.Errorf("slow 聚合错误（min 须取后出现的 100 而非首样本 300）: %+v", rows[3])
	}

	const threshold = 1024.0 // KB/s
	if err := writeSpeedFilterCSVs(outDir, rows, threshold); err != nil {
		t.Fatalf("write classified: %v", err)
	}
	readCSV := func(name string) [][]string {
		f, e := os.Open(filepath.Join(outDir, name))
		if e != nil {
			t.Fatalf("读 %s: %v", name, e)
		}
		defer f.Close()
		recs, e := csv.NewReader(f).ReadAll()
		if e != nil {
			t.Fatalf("读 %s: %v", name, e)
		}
		return recs
	}
	// 分类必须绑定到具体 URL 与数值：整体互换 fast/slow 标签也要红
	all := readCSV("speed_filter_all.csv")
	cat := map[string]string{}
	for i := 1; i < len(all); i++ {
		if len(all[i]) >= 7 {
			cat[all[i][0]] = all[i][6]
		}
	}
	if len(cat) != 4 || cat["https://fast.example.com/a.bin"] != "fast" || cat["https://slow.example.com/b.bin"] != "slow" || cat["https://higherr.example.com/d.bin"] != "fast" || cat["https://pin.example.com/e.bin"] != "fast" {
		t.Errorf("分类错误 cat=%v，期望 fast.example.com/higherr/pin=fast、slow.example.com=slow", cat)
	}
	if recs := readCSV("speed_filter_fast.csv"); len(recs) != 4 || recs[1][0] != "https://higherr.example.com/d.bin" || recs[1][1] != "4096.00" || recs[2][0] != "https://pin.example.com/e.bin" || recs[2][1] != "3072.00" || recs[3][0] != "https://fast.example.com/a.bin" || recs[3][1] != "2048.00" {
		t.Errorf("fast 文件错误: %v", recs)
	}
	if recs := readCSV("speed_filter_slow.csv"); len(recs) != 2 || recs[1][0] != "https://slow.example.com/b.bin" || recs[1][1] != "200.00" {
		t.Errorf("slow 文件错误: %v", recs)
	}

	// 生成被 speed.go 检测并覆盖使用的变量文件：check/platform/speed_var.go
	// 选择策略：平均速度 >= threshold、错误率 < 50%、排除 placeholder 标记、按平均速度降序（见 selectCuratedSpeedURLs）
	selected := selectCuratedSpeedURLs(rows, threshold)

	if len(selected) != 1 || selected[0].URL != "https://fast.example.com/a.bin" {
		t.Errorf("selected=%v，期望仅 fast.example.com 一条入选", selected)
	}
	for _, s := range selected {
		if s.URL == "https://higherr.example.com/d.bin" {
			t.Errorf("higherr（错误率 100%%）不应入选，说明生产错误率判断失效")
		}
		if s.URL == "https://pin.example.com/e.bin" {
			t.Errorf("pin（contains-latest）不应入选，说明生产 placeholder 排除失效")
		}
	}

	// 组装 Go 源码
	// 采用直接声明并初始化变量：var fastSpeedTestURLs = []string{...}
	//
	// 生产文件由测试生成属于例外流程，必须显式开启：只有在明确想刷新精选列表时才跑
	// GENERATE_SPEED_URLS=1 go test -run TestAggregateSpeedResults ./check/platform/
	// 否则普通 go test 会在网络受限时把已有的 URL 列表覆盖成空数组。
	if os.Getenv("GENERATE_SPEED_URLS") != "1" {
		t.Log("未设置 GENERATE_SPEED_URLS=1，跳过生成 speed_var.go（保护已有精选列表）")
		return
	}
	if len(selected) == 0 {
		t.Fatalf("聚合结果为空，拒绝生成 speed_var.go")
	}
	// 数量下限：样本过少时覆盖现有列表属于隐性退化，宁可保留旧数据并报错。
	// 现有列表越大，越要警惕一次小样本刷新把它砍掉。
	if len(selected) < len(fastSpeedTestURLs)/2 {
		t.Errorf("聚合结果仅 %d 条，不足现有 %d 条的一半，拒绝覆盖 speed_var.go",
			len(selected), len(fastSpeedTestURLs))
		return
	}
	genPath := "speed_var.go"
	if err := os.MkdirAll(filepath.Dir(genPath), 0o755); err != nil {
		t.Fatalf("mkdir for speed_var.go: %v", err)
	}
	// 先写临时文件再原子改名：中途失败不会留下半截 speed_var.go 导致包编译失败。
	tmpPath := genPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(tmpPath) // 成功改名后此处为 no-op
	}()
	// 写入文件头（直接声明变量，而不是在 init 中赋值）
	// 遵循 Go 生成文件约定：首行 "Code generated ... DO NOT EDIT."
	header := fmt.Sprintf(`// Code generated by TestAggregateSpeedResults at %s; DO NOT EDIT.
// 该文件通过聚合 test_output/speed_results*.csv 生成，收录精选测速 URL。
// 非空时 speed.go 的 init() 用它替代静态列表（精选条目均来自 SpeedTestURLs），为空才回退静态列表。

package platform

var fastSpeedTestURLs = []string{
`, time.Now().Format("2006-01-02 15:04:05"))
	if _, err := f.WriteString(header); err != nil {
		t.Fatalf("write header: %v", err)
	}
	for _, s := range selected {
		line := fmt.Sprintf("\t\"%s\", // avg: %.2f KB/s, samples: %d, errors: %d\n", s.URL, s.Avg, s.Count, s.Errors)
		if _, err := f.WriteString(line); err != nil {
			t.Fatalf("write line: %v", err)
		}
	}
	if _, err := f.WriteString("}\n"); err != nil {
		t.Fatalf("write tail: %v", err)
	}
	// 关闭后再改名，Windows 上打开的文件无法 rename。
	if err := f.Close(); err != nil {
		t.Fatalf("close temp file: %v", err)
	}
	if err := os.Rename(tmpPath, genPath); err != nil {
		t.Fatalf("rename temp to speed_var.go: %v", err)
	}
	t.Logf("generated curated list: %s (items=%d)", genPath, len(selected))
}
