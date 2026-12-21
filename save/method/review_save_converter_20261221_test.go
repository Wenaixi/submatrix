package method

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

// save-r1：分析报告必须原子落盘。
//
// 旧实现 os.WriteFile 先截断再写，而 /api/analysis-report 无锁并发读取同一文件，
// 读者能稳定观察到空/半截内容。原子写的判据：读者永远只能看到完整的新旧两版之一。
func TestStatsSaveAtomicUnderConcurrentRead(t *testing.T) {
	dir := t.TempDir()
	saver := &StatsSaver{StatsPath: dir}
	const filename = "subs-analysis.yaml"
	target := filepath.Join(dir, filename)

	oldPayload := bytes.Repeat([]byte("a"), 1<<20)
	newPayload := bytes.Repeat([]byte("b"), 4<<20)
	if err := os.WriteFile(target, oldPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	var stop atomic.Bool
	var bad atomic.Int32
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			got, err := os.ReadFile(target)
			if err != nil {
				continue
			}
			if !bytes.Equal(got, oldPayload) && !bytes.Equal(got, newPayload) {
				bad.Add(1)
				return
			}
		}
	}()

	for i := 0; i < 10; i++ {
		if err := saver.Save(newPayload, filename, "test"); err != nil {
			t.Fatalf("Save 失败: %v", err)
		}
	}
	stop.Store(true)
	wg.Wait()
	if n := bad.Load(); n > 0 {
		t.Fatalf("并发读取观察到 %d 次半截内容（写入非原子）", n)
	}
}
