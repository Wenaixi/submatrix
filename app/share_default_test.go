package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// 这组测试守护「每个组都默认有一条永久分享链接」这一承诺。
// 关键契约：幂等、改名后链接码不变、删组连带删默认但保留手动分享、默认项不可删。

// newMemStore 构造完全隔离的分享存储。
//
// 不能用 NewShareStore：它会读真实的 output/shares.json，于是
//  (1) 测试之间共享磁盘状态，前一个测试的分享会漏到后一个测试里；
//  (2) 测试会往仓库的 output 目录写数据，污染真实运行产物。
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

	if got := s.EnsureDefaultShares(groups); got != 2 {
		t.Fatalf("首次应为 2 个组各建一条，实际建了 %d 条", got)
	}
	// 再跑两次，一条都不该新建（这是「重启不产生重复链接」的保证）
	for i := 0; i < 2; i++ {
		if got := s.EnsureDefaultShares(groups); got != 0 {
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
	s.EnsureDefaultShares([]string{"grp"})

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
	s.EnsureDefaultShares([]string{"grp"})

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
	s.Toggle(id, false)
	s.EnsureDefaultShares([]string{"grp"})

	for _, sh := range s.List() {
		if sh.ID == id && sh.Enabled {
			t.Fatal("补齐默认分享时不应把用户停用的默认分享重新启用")
	}
	}
}

func TestMigrateGroupNameKeepsShareCode(t *testing.T) {
	s := newMemStore(t)
	s.EnsureDefaultShares([]string{"old-group"})

	var before string
	for _, sh := range s.List() {
		if sh.Default && sh.GroupName == "old-group" {
			before = sh.ID
		}
	}
	if before == "" {
		t.Fatal("未找到默认分享")
	}

	if !s.MigrateGroupName("old-group", "new-group") {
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
	s.EnsureDefaultShares([]string{"grp"})
	manual, err := s.Create("grp", "手动分享", time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	s.MigrateGroupName("grp", "renamed")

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
	s.EnsureDefaultShares([]string{"keep", "gone"})
	manualOfGone, err := s.Create("gone", "手动分享", time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}

	removed := s.PruneDefaults([]string{"keep"})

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
	s.EnsureDefaultShares([]string{"old"})

	var code string
	for _, sh := range s.List() {
		if sh.Default && sh.GroupName == "old" {
			code = sh.ID
		}
	}

	// 场景：old 改名为 new，且 old 不在新列表里。
	// 若顺序颠倒（先 prune 再 migrate），old 的默认分享会被删，
	// 再为 new 建一条新码——老链接死掉。这里验证顺序正确。
	s.SyncSharesWithGroups([]string{"new"}, []GroupRename{{Old: "old", New: "new"}})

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
	s.EnsureDefaultShares([]string{"grp"})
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
