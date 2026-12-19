package assets

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/oschwald/maxminddb-golang/v2"
)

// 对应 glue-17：在线更新必须「先下到临时文件、校验通过再原子替换」。
// 旧实现先把线上库改名成 .bak 再直接下载到正式路径，
// 下载窗口内被杀就留下截断文件，而 OpenMaxMindDB 只要文件存在就跳过解压。
func TestInstallMMDBKeepsOldFileWhenDownloadTruncated(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "GeoLite2-Country.mmdb")
	if err := os.WriteFile(dbPath, []byte("OLD-DB"), 0o644); err != nil {
		t.Fatalf("准备旧库失败: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 声明 4096 字节，只给 5 字节：模拟下载中途断开
		w.Header().Set("Content-Length", "4096")
		_, _ = w.Write([]byte("short"))
	}))
	defer srv.Close()

	if err := installMMDBDownload(srv.URL, dbPath); err == nil {
		t.Fatal("截断的下载必须判定失败")
	}

	got, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("线上库被下载流程破坏: %v", err)
	}
	if string(got) != "OLD-DB" {
		t.Fatalf("线上库被覆盖，内容变成 %q", string(got))
	}
	if _, err := os.Stat(dbPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("失败后残留临时文件，下次启动会误判为可用")
	}
}

// 校验判据：过小/非 mmdb 的文件一律拒绝，避免把错误页写成数据库。
func TestValidateMMDBRejectsBadFile(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.mmdb")
	if err := os.WriteFile(bad, []byte("not-a-db"), 0o644); err != nil {
		t.Fatalf("准备坏文件失败: %v", err)
	}
	if err := validateMMDBFile(bad); err == nil {
		t.Fatal("过小/非法的 mmdb 必须校验失败")
	}
}

// DatabaseType 断言：ASN 库冒充 Country 库时必须被拒。
// 用内嵌 Country 库的真实文件改名冒充：把期望类型设为 ASN 应失败，设为 Country 应通过（体积已够大）。
func TestValidateMMDBDatabaseTypeAssertion(t *testing.T) {
	// 从内嵌库解压出一份真实 mmdb 作为测试样本。
	tmp := filepath.Join(t.TempDir(), "GeoLite2-Country.mmdb")
	if err := decompressEmbeddedMMDB(tmp); err != nil {
		t.Fatalf("解压内嵌库失败（内嵌库应始终在仓）: %v", err)
	}
	db, err := maxminddb.Open(tmp)
	if err != nil {
		t.Fatalf("无法打开内嵌库（内嵌库应始终有效）: %v", err)
	}
	dt := db.Metadata.DatabaseType
	_ = db.Close()
	if dt == "" {
		t.Fatal("内嵌库 DatabaseType 为空，无法验证断言")
	}
	t.Logf("内嵌库 DatabaseType=%q", dt)

	// 期望类型不匹配时必须拒绝——这能证明断言逻辑真的在执行。
	if err := validateMMDBFileExpected(tmp, "GeoLite2-ASN"); err == nil {
		t.Fatal("DatabaseType 不匹配时必须拒绝（ASN 冒充 Country）")
	}
	// 期望类型正确时通过。
	if err := validateMMDBFileExpected(tmp, dt); err != nil {
		t.Fatalf("DatabaseType 正确时不应拒绝: %v", err)
	}
}

// GLUE-7 回归：临时文件必须唯一名，不得再出现固定的 dbPath+".tmp"。
// 并发解压两次到同一目标，最终库必须能正常打开（互覆会留下混合体开失败）。
func TestDecompressEmbeddedMMDBNoFixedTmpAndConcurrentSafe(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "GeoLite2-Country.mmdb")
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- decompressEmbeddedMMDB(target) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("并发解压失败: %v", err)
		}
	}
	db, err := maxminddb.Open(target)
	if err != nil {
		t.Fatalf("并发解压后的库必须可打开（被互覆会成混合体）: %v", err)
	}
	_ = db.Close()
	if _, err := os.Stat(target + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("禁止固定 .tmp 名残留（GLUE-7）")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录失败: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") && e.Name() != "GeoLite2-Country.mmdb" {
			t.Errorf("发现临时文件残留: %s", e.Name())
		}
	}
}

// U7 回归：publish 段必须在 mmdbPublishMu 内串行执行。
// rename 替身在临界区内先原子计数再阻塞：若 publish 不持锁，第二个调用会重叠进入，
// maxConcurrent 被实测 >1 而红；持锁时后来者只能等第一个返回，恒为 1。
func TestPublishMMDBSerializesAndPreserves(t *testing.T) {
	origInterval, origRename := mmdbRenameRetryInterval, mmdbRenameFn
	mmdbRenameRetryInterval = time.Millisecond
	t.Cleanup(func() { mmdbRenameRetryInterval, mmdbRenameFn = origInterval, origRename })

	dir := t.TempDir()
	target := filepath.Join(dir, "GeoLite2-Country.mmdb")
	if err := os.WriteFile(target, []byte("OLD"), 0o644); err != nil {
		t.Fatalf("准备目标失败: %v", err)
	}

	var inFlight, maxConcurrent atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{}, 8)
	mmdbRenameFn = func(oldPath, newPath string) error {
		cur := inFlight.Add(1)
		for {
			old := maxConcurrent.Load()
			if cur <= old || maxConcurrent.CompareAndSwap(old, cur) {
				break
			}
		}
		entered <- struct{}{}
		<-release // 阻塞在临界区内：无锁时第二路会叠进来，有锁时只能排队
		defer inFlight.Add(-1)
		return os.Rename(oldPath, newPath)
	}

	var wg sync.WaitGroup
	for i := range 4 {
		tmp := filepath.Join(dir, "tmp-"+string(rune('a'+i)))
		if err := os.WriteFile(tmp, []byte("NEW"), 0o644); err != nil {
			t.Fatalf("准备临时文件失败: %v", err)
		}
		wg.Add(1)
		go func(tmpPath string) {
			defer wg.Done()
			_ = publishMMDBAtomically(tmpPath, target)
		}(tmp)
	}

	// 等首个调用进入临界区，再给后来者窗口看是否重叠进来。
	<-entered
	select {
	case <-entered:
		// 无锁时第二路已重叠进入：立刻放行并在下面断言红。
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	wg.Wait()

	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("publish 临界区重叠：maxConcurrent=%d，want 1（未持 mmdbPublishMu）", got)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("发布后读目标失败: %v", err)
	}
	if string(got) != "NEW" {
		t.Fatalf("并发发布后目标应为完整 NEW，得到 %q", string(got))
	}
	// 锁必须在发布结束后释放，后续单次发布应能立即成功（此时替身 release 已关，不再阻塞）。
	tmp := filepath.Join(dir, "tmp-final")
	if err := os.WriteFile(tmp, []byte("FINAL"), 0o644); err != nil {
		t.Fatalf("准备最终临时文件失败: %v", err)
	}
	if err := publishMMDBAtomically(tmp, target); err != nil {
		t.Fatalf("锁释放后发布应成功: %v", err)
	}
}

// U7 追加回归：publish 与 Open 损坏重建路径交错时不得删缺失好库。
// 用 mmdbRenameFn 替身卡住首个发布在临界区内，重建段若不持同一把锁会叠进来删目标：
// 无锁时 maxConcurrent>1 且/或最终库缺失可打开失败；持锁时重建排队，最终库完整可打开。
func TestPublishAndRebuildInterleaveKeepsDB(t *testing.T) {
	origInterval, origRename := mmdbRenameRetryInterval, mmdbRenameFn
	mmdbRenameRetryInterval = time.Millisecond
	t.Cleanup(func() { mmdbRenameRetryInterval, mmdbRenameFn = origInterval, origRename })

	dir := t.TempDir()
	// 真实入口 OpenMaxMindDB("") 走 resolveDBPath→method.NewLocalSaver，
	// 它只读 config.GlobalConfig.OutputDir（OUTPUT_PATH 环境变量无效）。
	// 把 OutputDir 指到 tempdir/output 并 Cleanup 还原整份 GlobalConfig，防污染真实 output、与并行测试串扰。
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
	origCfg := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = origCfg })
	cfg := *origCfg
	outputDir := filepath.Join(dir, "output")
	cfg.OutputDir = outputDir
	config.GlobalConfig = &cfg
	if err := os.MkdirAll(filepath.Join(outputDir, "MaxMindData"), 0o755); err != nil {
		t.Fatalf("准备 MaxMindData 目录失败: %v", err)
	}
	target := filepath.Join(outputDir, "MaxMindData", "GeoLite2-Country.mmdb")
	// 先解压一份真实内嵌库作好库（走带锁 decompress），保证可打开判据真实。
	if err := decompressEmbeddedMMDB(target); err != nil {
		t.Fatalf("解压内嵌库失败（内嵌库应始终在仓，失败即资产或代码损坏）: %v", err)
	}
	// 发布源必须在替身装上之前备好（解压本身也走 publish 的 rename 替身）。
	src := filepath.Join(dir, "src.mmdb")
	if err := decompressEmbeddedMMDB(src); err != nil {
		t.Fatalf("准备发布源失败: %v", err)
	}

	var inFlight, maxConcurrent atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{}, 8)
	var blockOnce atomic.Bool
	blockOnce.Store(true)
	mmdbRenameFn = func(oldPath, newPath string) error {
		cur := inFlight.Add(1)
		for {
			old := maxConcurrent.Load()
			if cur <= old || maxConcurrent.CompareAndSwap(old, cur) {
				break
			}
		}
		defer inFlight.Add(-1)
		if blockOnce.CompareAndSwap(true, false) {
			entered <- struct{}{}
			<-release
		}
		return os.Rename(oldPath, newPath)
	}

	t.Run("publish卡临界区时重建应排队", func(t *testing.T) {
		// 先把目标弄坏，使重建助手走「删-重建」分支。
		if err := os.WriteFile(target, []byte("CORRUPT"), 0o644); err != nil {
			t.Fatalf("弄坏目标失败: %v", err)
		}

		pubDone := make(chan error, 1)
		go func() { pubDone <- publishMMDBAtomically(src, target) }()
		<-entered // publish 已在临界区内阻塞

		rebuildDone := make(chan error, 1)
		go func() {
			// 直接打真实入口，锁在 OpenMaxMindDB 内部：去锁时本断言应红，
			// 测试不得在外层先持锁代劳（那会绕过被测入口假绿）。
			db, err := OpenMaxMindDB("")
			if db != nil {
				_ = db.Close()
			}
			rebuildDone <- err
		}()

		// 无锁时重建会叠进临界区并改 maxConcurrent；持锁时 300ms 内不应出现第二次进入。
		select {
		case <-entered:
		case <-time.After(300 * time.Millisecond):
		}
		close(release)

		if err := <-pubDone; err != nil {
			t.Fatalf("并发 publish 失败: %v", err)
		}
		if err := <-rebuildDone; err != nil {
			t.Fatalf("并发重建失败: %v", err)
		}
		if got := maxConcurrent.Load(); got != 1 {
			t.Fatalf("publish 与重建临界区重叠：maxConcurrent=%d，want 1（重建未与 publish 同锁）", got)
		}
		// 最终库必须存在、路径就是受控 target 且可打开，不得被删缺失或留截断。
		if resolved, rerr := os.Stat(target); rerr != nil || resolved.IsDir() {
			t.Fatalf("受控 target 应为完整文件: stat err=%v info=%v", rerr, resolved)
		}
		db, err := maxminddb.Open(target)
		if err != nil {
			t.Fatalf("交错后最终库应完整可打开: %v", err)
		}
		_ = db.Close()
	})
}

// 损坏库必须隔离为 .bad 后重建，而不是直接删除：
// 重建失败时还能把上一版完整库恢复回来。
func TestOpenMaxMindDBCorruptFileIsolatedAndRebuilt(t *testing.T) {
	writeCorrupt := func(t *testing.T) string {
		t.Helper()
		dbPath := filepath.Join(t.TempDir(), "GeoLite2-Country.mmdb")
		if err := os.WriteFile(dbPath, []byte("CORRUPT"), 0o644); err != nil {
			t.Fatalf("准备损坏库失败: %v", err)
		}
		return dbPath
	}

	t.Run("重建成功清理隔离文件", func(t *testing.T) {
		dbPath := writeCorrupt(t)
		mmdbPublishMu.Lock()
		db, err := openMaxMindDBLocked(dbPath)
		mmdbPublishMu.Unlock()
		if err != nil {
			t.Fatalf("损坏库应由内嵌库重建成功: %v", err)
		}
		_ = db.Close()
		if _, err := os.Stat(dbPath + ".bad"); !os.IsNotExist(err) {
			t.Fatalf("重建成功后应清理隔离文件，实际 err=%v", err)
		}
	})

	t.Run("重建失败恢复原库", func(t *testing.T) {
		dbPath := writeCorrupt(t)
		origMin := mmdbMinBytes
		mmdbMinBytes = 1 << 62 // 让内嵌库校验必然失败
		t.Cleanup(func() { mmdbMinBytes = origMin })

		mmdbPublishMu.Lock()
		_, err := openMaxMindDBLocked(dbPath)
		mmdbPublishMu.Unlock()
		if err == nil {
			t.Fatal("内嵌库校验失败时必须返回错误")
		}
		if _, err := os.Stat(dbPath + ".bad"); !os.IsNotExist(err) {
			t.Fatalf("恢复后不应残留 .bad，实际 err=%v", err)
		}
		got, readErr := os.ReadFile(dbPath)
		if readErr != nil || string(got) != "CORRUPT" {
			t.Fatalf("重建失败必须恢复原库，实际内容 %q err=%v", got, readErr)
		}
	})
}
