package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// 这组测试守护「每个组都默认有一条永久分享链接」这一承诺。
// 关键契约：幂等、改名后链接码不变、删组连带删默认但保留手动分享、默认项不可删。

// newMemStore 构造完全隔离的分享存储。
//
// 不能用 NewShareStore：它会读真实的 output/shares.json，于是
//
//	(1) 测试之间共享磁盘状态，前一个测试的分享会漏到后一个测试里；
//	(2) 测试会往仓库的 output 目录写数据，污染真实运行产物。
//
// 这里用 t.TempDir() 提供落盘位置，测试既不互相影响也不碰真实目录。
func newMemStore(t *testing.T) *ShareStore {
	t.Helper()
	dir := t.TempDir()
	return &ShareStore{
		shares:    make(map[string]*Share),
		stats:     make(map[string]*ShareStats),
		path:      filepath.Join(dir, "shares.json"),
		statsPath: filepath.Join(dir, "share_stats.json"),
	}
}

// useTestStore 把全局单例临时指向测试 store，供 handler 类测试使用，
// 并在测试结束时还原，避免污染后续测试。
func useTestStore(t *testing.T, s *ShareStore) {
	t.Helper()
	prev := shareStore
	shareStore = s
	t.Cleanup(func() { shareStore = prev })
}

// defaultCount 统计某组的默认分享条数。
func defaultCount(s *ShareStore, group string) int {
	n := 0
	for _, sh := range s.List() {
		if sh.Default && sh.GroupName == group {
			n++
		}
	}
	return n
}

func TestEnsureDefaultSharesIdempotent(t *testing.T) {
	s := newMemStore(t)
	groups := []string{"free-a", "mtf"}

	if got, _ := s.EnsureDefaultShares(groups); got != 2 {
		t.Fatalf("首次应为 2 个组各建一条，实际建了 %d 条", got)
	}
	// 再跑两次，一条都不该新建（这是「重启不产生重复链接」的保证）
	for i := 0; i < 2; i++ {
		if got, _ := s.EnsureDefaultShares(groups); got != 0 {
			t.Fatalf("第 %d 次重复调用新建了 %d 条，应幂等", i+2, got)
		}
	}
	for _, g := range groups {
		if c := defaultCount(s, g); c != 1 {
			t.Fatalf("组 %s 的默认分享应为 1 条，实际 %d 条", g, c)
		}
	}
}

func TestEnsureDefaultSharesIsPermanentAndCoversAllFiles(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"grp"})

	for _, sh := range s.List() {
		if !sh.Default {
			continue
		}
		if !sh.ExpiresAt.IsZero() {
			t.Fatalf("默认分享必须永不过期，实际 ExpiresAt=%v", sh.ExpiresAt)
		}
		if len(sh.Files) != 0 {
			t.Fatalf("默认分享必须覆盖全部文件，实际 Files=%v", sh.Files)
		}
		if !sh.Enabled {
			t.Fatal("新建的默认分享应处于启用状态")
		}
		if sh.Note != DefaultShareNote {
			t.Fatalf("默认分享备注应为 %q，实际 %q", DefaultShareNote, sh.Note)
		}
	}
}

func TestEnsureDefaultSharesKeepsDisabledState(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"grp"})

	// 用户停用默认分享，再跑一次补齐：必须保持停用，不能被「补齐」重新打开。
	// 停用是用户表达「我不想分享这个组」的唯一手段（默认项不可删），
	// 擅自重启等于剥夺这个手段。
	var id string
	for _, sh := range s.List() {
		if sh.Default {
			id = sh.ID
		}
	}
	if id == "" {
		t.Fatal("未找到默认分享")
	}
	_, _ = s.Toggle(id, false)
	_, _ = s.EnsureDefaultShares([]string{"grp"})

	for _, sh := range s.List() {
		if sh.ID == id && sh.Enabled {
			t.Fatal("补齐默认分享时不应把用户停用的默认分享重新启用")
		}
	}
}

func TestMigrateGroupNameKeepsShareCode(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"old-group"})

	var before string
	for _, sh := range s.List() {
		if sh.Default && sh.GroupName == "old-group" {
			before = sh.ID
		}
	}
	if before == "" {
		t.Fatal("未找到默认分享")
	}

	if ok, _ := s.MigrateGroupName("old-group", "new-group"); !ok {
		t.Fatal("改名迁移应返回 true")
	}

	// 核心契约：分享码不变，因此已发出去的链接继续有效。
	sh, ok := s.Get(before)
	if !ok {
		t.Fatalf("改名后分享码 %s 应仍然存在，实际已消失", before)
	}
	if sh.GroupName != "new-group" {
		t.Fatalf("改名后组名应为 new-group，实际 %s", sh.GroupName)
	}
	if !sh.Default {
		t.Fatal("改名后仍应是默认分享")
	}
}

func TestMigrateGroupNameIgnoresManualShares(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"grp"})
	manual, err := s.Create("grp", "手动分享", time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	_, _ = s.MigrateGroupName("grp", "renamed")

	// 手动分享不跟随改名：用户建它是为了自己引用，悄悄改挂等于替他做决定。
	got, ok := s.Get(manual.ID)
	if !ok {
		t.Fatal("手动分享不应消失")
	}
	if got.GroupName != "grp" {
		t.Fatalf("手动分享的组名不应被改名波及，实际 %s", got.GroupName)
	}
}

func TestPruneDefaultsDeletesOnlyDefaultOfRemovedGroup(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"keep", "gone"})
	manualOfGone, err := s.Create("gone", "手动分享", time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	removed, _ := s.PruneDefaults([]string{"keep"})

	if removed != 1 {
		t.Fatalf("应只删 1 条默认分享，实际删了 %d 条", removed)
	}
	if c := defaultCount(s, "keep"); c != 1 {
		t.Fatalf("保留组的默认分享不应被删，实际剩 %d 条", c)
	}
	// 用户的分享即使组没了也不擅自删
	if _, ok := s.Get(manualOfGone.ID); !ok {
		t.Fatal("已删组的手动分享应保留")
	}
}

func TestSyncSharesWithGroupsRenameThenPruneOrder(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"old"})

	var code string
	for _, sh := range s.List() {
		if sh.Default && sh.GroupName == "old" {
			code = sh.ID
		}
	}

	// 场景：old 改名为 new，且 old 不在新列表里。
	// 若顺序颠倒（先 prune 再 migrate），old 的默认分享会被删，
	// 再为 new 建一条新码——老链接死掉。这里验证顺序正确。
	_ = s.SyncSharesWithGroups([]string{"new"}, []GroupRename{{Old: "old", New: "new"}})

	sh, ok := s.Get(code)
	if !ok {
		t.Fatalf("改名场景下分享码 %s 不应消失（顺序颠倒才会消失）", code)
	}
	if sh.GroupName != "new" {
		t.Fatalf("组名应为 new，实际 %s", sh.GroupName)
	}
	if c := defaultCount(s, "new"); c != 1 {
		t.Fatalf("new 组应恰好 1 条默认分享，实际 %d 条", c)
	}
}

func TestDeleteShareHandlerRejectsDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"grp"})
	// handler 内部走 GetShareStore() 全局单例，必须指到测试 store，
	// 否则它会读真实的 output/shares.json，断言与删除都会落错对象。
	useTestStore(t, s)

	var defaultID string
	for _, sh := range s.List() {
		if sh.Default {
			defaultID = sh.ID
		}
	}
	if defaultID == "" {
		t.Fatal("未找到默认分享")
	}

	app := &App{}
	router := gin.New()
	router.POST("/api/shares/delete", app.deleteShareHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/shares/delete",
		strings.NewReader(`{"id":"`+defaultID+`"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("删除默认分享应被拒绝（400），实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "默认分享不能删除") {
		t.Fatalf("错误信息应说明默认分享不可删，实际: %s", w.Body.String())
	}
	// 必须真的没删掉
	if _, ok := s.Get(defaultID); !ok {
		t.Fatal("被拒绝的删除请求不应真的删除分享")
	}
}

// ---- 深度验证：伪造 renames 能否劫持别的组的默认分享 ----

// 这个测试守护一个真实的攻击/缺陷面：
// 若 renames 里的 old 指向「仍然存在」的组，说明它不是改名而是伪造。
// 当前实现会照办，把那个组还在用的默认分享改挂到 new，导致：
//   - 旧组 B 的老链接开始返回另一个组 A 的节点（跨组数据泄漏）
//   - 旧组 B 被 Ensure 补建一条新的默认分享，码变了，老链接彻底失效
//
// 因此 SyncSharesWithGroups 必须只接受「old 确已消失」的改名。
func TestSyncSharesRejectsForgedRenameOfLiveGroup(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"A", "B"})

	codeA, codeB := "", ""
	for _, sh := range s.List() {
		switch sh.GroupName {
		case "A":
			codeA = sh.ID
		case "B":
			codeB = sh.ID
		}
	}
	if codeA == "" || codeB == "" {
		t.Fatalf("前置失败：A 或 B 的默认分享缺失 (A=%q B=%q)", codeA, codeB)
	}

	// 伪造：B 明明还在，却声称「B 改名为 A」。
	_ = s.SyncSharesWithGroups([]string{"A", "B"}, []GroupRename{{Old: "B", New: "A"}})

	// 断言一：B 的默认分享必须仍挂在 B，且码不变（老链接继续指向 B 的内容）
	shB, ok := s.Get(codeB)
	if !ok {
		t.Fatalf("B 的默认分享码 %s 不应消失", codeB)
	}
	if shB.GroupName != "B" {
		t.Fatalf("伪造改名不应把 B 的默认分享改挂到 %q（跨组内容泄漏）", shB.GroupName)
	}

	// 断言二：A 必须只有一条默认分享（不能因为劫持变成两条）
	if c := defaultCount(s, "A"); c != 1 {
		t.Fatalf("A 应恰好 1 条默认分享，实际 %d 条（伪造改名造成了重复）", c)
	}
	// 断言三：B 也只能有一条
	if c := defaultCount(s, "B"); c != 1 {
		t.Fatalf("B 应恰好 1 条默认分享，实际 %d 条", c)
	}
}

// 改名到不存在的组：必须忽略，不能凭空造出一个指向不存在组的默认分享。
func TestSyncSharesIgnoresRenameToMissingGroup(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"real"})

	var code string
	for _, sh := range s.List() {
		if sh.GroupName == "real" {
			code = sh.ID
		}
	}

	_ = s.SyncSharesWithGroups([]string{"real"}, []GroupRename{{Old: "real", New: "ghost"}})

	sh, ok := s.Get(code)
	if !ok {
		t.Fatalf("默认分享码 %s 不应消失", code)
	}
	if sh.GroupName != "real" {
		t.Fatalf("改名目标组不存在时应忽略，实际改挂到了 %q", sh.GroupName)
	}
}

// 目标组已有默认分享时迁移必须显式拒绝：继续迁移会让同一组出现两条默认分享，
// 而 Ensure 认「已有」不再补齐，重复项只能靠人工清理。
func TestMigrateGroupNameRejectsTargetWithDefault(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"X", "Z"})
	codes := map[string]string{}
	for _, sh := range s.List() {
		if sh.Default {
			codes[sh.GroupName] = sh.ID
		}
	}
	if codes["X"] == "" || codes["Z"] == "" {
		t.Fatalf("前置失败：X/Z 的默认分享缺失 (%v)", codes)
	}

	if _, err := s.MigrateGroupName("Z", "X"); err == nil {
		t.Fatal("目标组已有默认分享时应返回错误，实际 nil")
	}

	// 两组的默认分享条数与分享码都必须原样保留。
	for _, g := range []string{"X", "Z"} {
		if c := defaultCount(s, g); c != 1 {
			t.Fatalf("组 %s 应恰好 1 条默认分享，实际 %d 条", g, c)
		}
		if sh, ok := s.Get(codes[g]); !ok || sh.GroupName != g {
			t.Fatalf("组 %s 的默认分享码 %s 不应变化 (ok=%v)", g, codes[g], ok)
		}
	}
}

// 链式改名清单（X→Y, Z→X）不应被当作两条独立改名执行：
// X 仍在最终配置里，X→Y 命中「旧组仍在配置中」的防劫持判据；
// Z→X 则因 X 已有默认分享被 MigrateGroupName 拒绝。
// 这是正确语义：前端已把 A→B→C 收敛成 A→C，后端不应为链式输入放开判据，
// 否则伪造清单就能劫持别的组的默认分享。本测试锁定「拒绝之后数据无损」。
func TestSyncSharesRejectsChainedRenamesWithoutDamage(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"X", "Z"})
	codes := map[string]string{}
	for _, sh := range s.List() {
		if sh.Default {
			codes[sh.GroupName] = sh.ID
		}
	}

	err := s.SyncSharesWithGroups([]string{"X", "Y"}, []GroupRename{
		{Old: "X", New: "Y"},
		{Old: "Z", New: "X"},
	})
	if err == nil {
		t.Fatal("链式改名应被拒绝，实际成功")
	}
	// 拒绝之后两组的默认分享必须原样保留：条数不变、分享码不变、归属不变。
	for _, g := range []string{"X", "Z"} {
		if c := defaultCount(s, g); c != 1 {
			t.Fatalf("组 %s 应恰好 1 条默认分享，实际 %d 条", g, c)
		}
		if sh, ok := s.Get(codes[g]); !ok || sh.GroupName != g {
			t.Fatalf("组 %s 的默认分享码 %s 不应变化 (ok=%v)", g, codes[g], ok)
		}
	}
}

// 重启幂等：同一份数据连跑三次 Ensure，码与条数都不变。
func TestEnsureDefaultSharesStableAcrossRestarts(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"g1", "g2"})
	_ = s.Flush()

	before := map[string]string{}
	for _, sh := range s.List() {
		before[sh.GroupName] = sh.ID
	}
	for i := 0; i < 3; i++ {
		if n, _ := s.EnsureDefaultShares([]string{"g1", "g2"}); n != 0 {
			t.Fatalf("第 %d 次重复 Ensure 新建了 %d 条", i+1, n)
		}
	}
	for _, sh := range s.List() {
		if want := before[sh.GroupName]; want != sh.ID {
			t.Fatalf("组 %s 的默认分享码变了：%s -> %s", sh.GroupName, want, sh.ID)
		}
	}
}

// ---- 深度验证：并发下的一致性 ----
//
// SyncSharesWithGroups 由三个独立加锁的方法组成（迁移/剔除/补齐），
// 中间存在瞬时状态。这个测试确认：并发读不会看到「同一组两条默认分享」
// 这类破坏不变式的状态。
//
// 结构上刻意让读者的生命周期严格包在写者之内：
// 写者跑完后关闭 stop，读者看到 stop 才退出，最后统一 wg.Wait。
// 不能反过来 close(stop) 先于写者结束——那样读者立即退出，测试等于没跑。
func TestSyncSharesConcurrentReadsSeeConsistentState(t *testing.T) {
	s := newMemStore(t)
	_, _ = s.EnsureDefaultShares([]string{"a", "b", "c"})

	stop := make(chan struct{})
	var readerWG sync.WaitGroup
	var writerWG sync.WaitGroup

	// 读者：两个 goroutine 不断检查不变式，直到 stop 关闭。
	for r := 0; r < 2; r++ {
		readerWG.Add(1)
		go func() {
			defer readerWG.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				// 一次性快照里同一组不能出现两条默认分享。
				counts := map[string]int{}
				for _, sh := range s.List() {
					if !sh.Default {
						continue
					}
					counts[sh.GroupName]++
					if counts[sh.GroupName] > 1 {
						t.Errorf("瞬时状态出现重复默认分享：组 %s 有 %d 条",
							sh.GroupName, counts[sh.GroupName])
						return
					}
				}
			}
		}()
	}

	// 写者：反复改名/删组/补齐，制造中间状态。
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for i := 0; i < 200; i++ {
			_ = s.SyncSharesWithGroups([]string{"a", "b", "c"}, nil)
			_ = s.SyncSharesWithGroups([]string{"b", "c"}, nil)
			_, _ = s.EnsureDefaultShares([]string{"a", "b", "c"})
		}
	}()

	writerWG.Wait() // 先等写者彻底结束
	close(stop)     // 再让读者退出
	readerWG.Wait() // 最后确保读者已退出，TempDir 才能安全清理
}

// TestFlushWritesOnlyStatsAfterHit 锁定分开的脏标记：
// 只有拉取命中时，Flush 只写 share_stats.json，不重写 shares.json。
func TestFlushWritesOnlyStatsAfterHit(t *testing.T) {
	s := newMemStore(t)
	sh, err := s.Create("g1", "", time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// 在 shares.json 放哨兵：Flush 若仍无条件重写 shares，就会把它覆盖掉。
	sentinel := []byte("sentinel-not-json")
	if err := os.WriteFile(s.path, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}

	s.RecordHit(sh.ID, "1.2.3.4", "all.yaml", "ua")
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(sentinel) {
		t.Fatalf("仅拉取命中时不应重写 shares.json，实际内容 %q", got)
	}
	stats, err := os.ReadFile(s.statsPath)
	if err != nil || !strings.Contains(string(stats), "1.2.3.4") {
		t.Fatalf("命中统计必须落盘: err=%v data=%q", err, stats)
	}
}
