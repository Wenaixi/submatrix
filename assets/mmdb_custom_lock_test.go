package assets

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 自定义路径 Open 必须与 publish 共用 mmdbPublishMu：持锁发布期间自定义 Open 应阻塞，
// 松锁后才继续。外部文件在锁外则会提前返回（损坏文件快速报错或误读发布中的一半）。
func TestMMDBCustomOpenRespectsPublishMu(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.mmdb")
	dst := filepath.Join(dir, "dst.mmdb")
	if err := os.WriteFile(src, []byte("not-a-mmdb"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 在 publish 临界区内注入阻塞替身，模拟发布 rename 长时间不返回。
	oldRename := mmdbRenameFn
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var once atomic.Bool
	mmdbRenameFn = func(old, new string) error {
		if once.CompareAndSwap(false, true) {
			entered <- struct{}{}
			<-release
		}
		return oldRename(old, new)
	}
	t.Cleanup(func() { mmdbRenameFn = oldRename })

	pubDone := make(chan error, 1)
	go func() { pubDone <- publishMMDBAtomically(src, dst) }()
	<-entered // 已持 mmdbPublishMu 并进入 rename

	openDone := make(chan error, 1)
	go func() {
		_, err := OpenMaxMindDB(src)
		openDone <- err
	}()

	// 发布临界区内自定义 Open 不应完成（同一把锁串行）。
	select {
	case err := <-openDone:
		t.Fatalf("自定义 Open 在 publish 持锁期间不应完成，提前返回 err=%v", err)
	case <-time.After(300 * time.Millisecond):
	}

	close(release)
	if err := <-pubDone; err != nil {
		t.Fatalf("publish 失败: %v", err)
	}
	// 松锁后 Open 应能继续（损坏文件会报错，但不应是「锁未生效」的假象）。
	select {
	case <-openDone:
	case <-time.After(5 * time.Second):
		t.Fatal("publish 完成后自定义 Open 应能继续")
	}
}

// 恢复分支与 publish 并发交错：恢复 rename 与发布 rename 必须串行（maxConcurrent==1），
// 且最终库完整（不被交错覆盖成残缺或旧版）。恢复助手内部不得重入加锁入口。
func TestMMDBRestoreSerializesWithPublish(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "geo.mmdb")
	bakPath := dbPath + ".bak"
	srcPath := filepath.Join(dir, "src.mmdb")
	// 初始状态：线上库缺失、只剩 .bak（旧版残缺态）；src 为待发布的新版内容。
	bakContent := []byte("bak-old-complete")
	srcContent := []byte("src-new-complete")
	if err := os.WriteFile(bakPath, bakContent, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcPath, srcContent, 0o644); err != nil {
		t.Fatal(err)
	}

	oldRename := mmdbRenameFn
	var inFlight, maxConcurrent atomic.Int32
	mmdbRenameFn = func(old, new string) error {
		cur := inFlight.Add(1)
		for {
			m := maxConcurrent.Load()
			if cur <= m || maxConcurrent.CompareAndSwap(m, cur) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		err := oldRename(old, new)
		inFlight.Add(-1)
		return err
	}
	t.Cleanup(func() { mmdbRenameFn = oldRename })

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); restoreStaleMMDBBackup(dbPath) }()
	go func() { defer wg.Done(); _ = publishMMDBAtomically(srcPath, dbPath) }()
	wg.Wait()

	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("恢复与发布 rename 并发数=%d want 1（未共用同一把锁）", got)
	}
	// 最终库必须是完整的一份字节（.bak 旧版或 src 新版，二选一，不得交错残缺）。
	data, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("最终库不可读: %v", err)
	}
	if string(data) != string(bakContent) && string(data) != string(srcContent) {
		t.Fatalf("最终库内容交错残缺: %q", data)
	}
}

