package config

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

// TestConfigSnapshotConsistency 在并发发布新快照的同时校验：
// 同一次 Current() 拿到的字段必须来自同一版本。
//
// 旧实现是 `一次原子快照发布` 整结构逐字段原地覆盖且无锁，
// 读者可能读到「新 CheckInterval + 旧 SpeedTestURL + 旧切片」的混合体
// （string/切片头撕裂甚至越界）。-race 下必报竞争；无 -race 时本测试
// 靠字段间的不变式也能抓到撕裂。
func TestConfigSnapshotConsistency(t *testing.T) {
	orig := Current()
	t.Cleanup(func() { Store(orig) })

	makeCfg := func(gen int) *Config {
		tags := make([]string, gen%7+1)
		for i := range tags {
			tags[i] = fmt.Sprintf("g%d-%d", gen, i)
		}
		return &Config{
			CheckInterval: gen,
			SpeedTestURL:  fmt.Sprintf("url-%d", gen),
			Platforms:     tags,
		}
	}
	Store(makeCfg(0))

	var stop atomic.Bool
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for gen := 1; !stop.Load(); gen++ {
			Store(makeCfg(gen))
		}
	}()

	errCh := make(chan error, 1)
	report := func(err error) {
		select {
		case errCh <- err:
		default:
		}
	}

	var readers sync.WaitGroup
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for n := 0; n < 5000; n++ {
				cfg := Current()
				if cfg == nil {
					report(fmt.Errorf("Current() 返回 nil"))
					return
				}
				if want := fmt.Sprintf("url-%d", cfg.CheckInterval); cfg.SpeedTestURL != want {
					report(fmt.Errorf("字段撕裂: CheckInterval=%d 但 SpeedTestURL=%q（期望 %q）",
						cfg.CheckInterval, cfg.SpeedTestURL, want))
					return
				}
				if wantLen := cfg.CheckInterval%7 + 1; len(cfg.Platforms) != wantLen {
					report(fmt.Errorf("切片头撕裂: gen=%d len(Platforms)=%d（期望 %d）",
						cfg.CheckInterval, len(cfg.Platforms), wantLen))
					return
				}
				for i, tag := range cfg.Platforms {
					if want := fmt.Sprintf("g%d-%d", cfg.CheckInterval, i); tag != want {
						report(fmt.Errorf("切片元素撕裂: gen=%d Platforms[%d]=%q（期望 %q）",
							cfg.CheckInterval, i, tag, want))
						return
					}
				}
			}
		}()
	}
	readers.Wait()
	stop.Store(true)
	writer.Wait()

	select {
	case err := <-errCh:
		t.Fatal(err)
	default:
	}
}

// TestUpdateDoesNotMutatePublishedSnapshot 固化 copy-on-write 契约：
// 通过 Mutate 修改后，旧快照必须保持原值，新快照才是当前值。
func TestUpdateDoesNotMutatePublishedSnapshot(t *testing.T) {
	orig := Current()
	t.Cleanup(func() { Store(orig) })

	base := &Config{APIKey: "old-key", Platforms: []string{"p1"}}
	Store(base)

	next := Mutate(func(c *Config) {
		c.APIKey = "new-key"
		c.Platforms = append([]string(nil), c.Platforms...)
		c.Platforms[0] = "p2"
	})

	if base.APIKey != "old-key" || base.Platforms[0] != "p1" {
		t.Fatalf("已发布快照被原地修改: %+v", base)
	}
	if next.APIKey != "new-key" || next.Platforms[0] != "p2" {
		t.Fatalf("新快照内容不对: %+v", next)
	}
	if Current() != next {
		t.Fatal("Update 后 Current() 应返回新快照")
	}
}

// TestStoreNilYieldsZeroConfig 固化：Current() 永不返回 nil，
// 显式 Store(nil) 等价于发布零值配置（与旧初始化 &Config{} 语义一致）。
func TestStoreNilYieldsZeroConfig(t *testing.T) {
	orig := Current()
	t.Cleanup(func() { Store(orig) })

	Store(nil)
	cfg := Current()
	if cfg == nil {
		t.Fatal("Store(nil) 后 Current() 不应为 nil")
	}
	if cfg.APIKey != "" || len(cfg.Groups) != 0 {
		t.Fatalf("Store(nil) 应得到零值配置，实际 %+v", cfg)
	}
}
