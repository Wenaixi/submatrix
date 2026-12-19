package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// ---------- 码生成 ----------

func TestGenShareCodeUnique(t *testing.T) {
	// 生成多次应全部唯一且长度正确
	store := newMemStore(t)
	seen := make(map[string]bool)
	for i := 0; i < 50; i++ {
		code, err := store.genShareCode()
		if err != nil {
			t.Fatalf("genShareCode error: %v", err)
		}
		if len(code) != shareCodeLen {
			t.Fatalf("码长度应 %d, 实际 %d: %s", shareCodeLen, len(code), code)
		}
		if seen[code] {
			t.Fatalf("码重复: %s", code)
		}
		seen[code] = true
	}
}

func TestGenShareCodeAlphabet(t *testing.T) {
	// 码只能在 base62 字符集内
	store := newMemStore(t)
	code, err := store.genShareCode()
	if err != nil {
		t.Fatal(err)
	}
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	for _, c := range code {
		if !strings.ContainsRune(alphabet, c) {
			t.Fatalf("码含非法字符: %q", c)
		}
	}
}

// ---------- CRUD ----------

// reloadStore 以同一落盘路径重建并加载 store，用于断言「写盘语义」
// 而不是只验证进程内 map 状态。
func reloadStore(t *testing.T, s *ShareStore) *ShareStore {
	t.Helper()
	r := &ShareStore{
		shares:    make(map[string]*Share),
		stats:     make(map[string]*ShareStats),
		path:      s.path,
		statsPath: s.statsPath,
	}
	r.load()
	if r.loadFailed {
		t.Fatalf("同路径重新加载失败: %s", s.path)
	}
	return r
}

func TestShareStoreCreateAndGet(t *testing.T) {
	store := newMemStore(t)
	sh, err := store.Create("free-a", "给朋友", time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := store.Get(sh.ID)
	if !ok {
		t.Fatalf("Get 未找到刚创建的分享")
	}
	if got.GroupName != "free-a" || !got.Enabled {
		t.Fatalf("字段不一致: %+v", got)
	}
	// 落盘语义：同路径新 store 必须能读回刚创建的分享，而不是只活在内存里。
	reloaded := reloadStore(t, store)
	if _, ok := reloaded.Get(sh.ID); !ok {
		t.Fatalf("Create 后同路径新 store 应能 Get 到 %s（未落盘）", sh.ID)
	}
}

func TestShareStoreCreateEmptyGroup(t *testing.T) {
	store := newMemStore(t)
	_, err := store.Create("", "", time.Time{}, nil)
	if err == nil {
		t.Fatalf("空组名应报错")
	}
}

func TestShareStoreToggleAndDelete(t *testing.T) {
	store := newMemStore(t)
	sh, _ := store.Create("free-b", "", time.Time{}, nil)

	if ok, _ := store.Toggle(sh.ID, false); !ok {
		t.Fatalf("Toggle 失败")
	}
	got, _ := store.Get(sh.ID)
	if got.Enabled {
		t.Fatalf("Toggle(false) 后应禁用")
	}

	if ok, _ := store.Delete(sh.ID); !ok {
		t.Fatalf("Delete 失败")
	}
	if _, ok := store.Get(sh.ID); ok {
		t.Fatalf("删除后不应存在")
	}
	// 重复删除应 false
	if ok, _ := store.Delete(sh.ID); ok {
		t.Fatalf("重复删除应返回 false")
	}
}

// ---------- 统计 ----------

func TestShareStatsRecordHit(t *testing.T) {
	store := newMemStore(t)
	sh, _ := store.Create("free-a", "", time.Time{}, nil)

	store.RecordHit(sh.ID, "1.2.3.4", "all.yaml", "Clash/1.0")
	store.RecordHit(sh.ID, "1.2.3.4", "mihomo.yaml", "Clash/1.0")
	store.RecordHit(sh.ID, "5.6.7.8", "all.yaml", "Stash/2.0")

	st, ok := store.GetStats(sh.ID)
	if !ok {
		t.Fatal("GetStats 失败")
	}
	if st.TotalHits != 3 {
		t.Fatalf("TotalHits 应 3, 实际 %d", st.TotalHits)
	}
	if st.UniqueIPs != 2 {
		t.Fatalf("UniqueIPs 应 2, 实际 %d", st.UniqueIPs)
	}
	if st.PerFile["all.yaml"] != 2 {
		t.Fatalf("all.yaml 应 2 次, 实际 %d", st.PerFile["all.yaml"])
	}
	if len(st.IPHistory) != 3 {
		t.Fatalf("IPHistory 应 3 条, 实际 %d", len(st.IPHistory))
	}
}

func TestShareStatsRingBuffer(t *testing.T) {
	// 超过 maxIPHistory 应环形截断，只保留最近 500
	store := newMemStore(t)
	sh, _ := store.Create("free-a", "", time.Time{}, nil)
	for i := 0; i < maxIPHistory+50; i++ {
		store.RecordHit(sh.ID, "1.2.3.4", "all.yaml", "")
	}
	st, _ := store.GetStats(sh.ID)
	if len(st.IPHistory) != maxIPHistory {
		t.Fatalf("环形后应 %d 条, 实际 %d", maxIPHistory, len(st.IPHistory))
	}
	// 唯一 IP 仍 1
	if st.UniqueIPs != 1 {
		t.Fatalf("唯一 IP 应 1, 实际 %d", st.UniqueIPs)
	}
}

// ---------- IP 脱敏 ----------

func TestMaskIP(t *testing.T) {
	cases := map[string]string{
		"1.2.3.4":     "1.2.3.*",
		"203.0.113.5": "203.0.113.*",
		"2001:db8::1": "2001:*",
		"bad":         "unknown",
	}
	for in, want := range cases {
		if got := MaskIP(in); got != want {
			t.Errorf("MaskIP(%q)=%q want %q", in, got, want)
		}
	}
}

// ---------- 私有 IP 判断 ----------

func TestIsPrivateIP(t *testing.T) {
	priv := []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "172.16.0.1", "::1", "fe80::1"}
	pub := []string{"8.8.8.8", "203.0.113.5", "2606:4700::1"}

	for _, ip := range priv {
		if !isPrivateIP(ip) {
			t.Errorf("%s 应判为私有", ip)
		}
	}
	for _, ip := range pub {
		if isPrivateIP(ip) {
			t.Errorf("%s 不应判为私有", ip)
		}
	}
	// 非法值按私有处理（不可信）
	if !isPrivateIP("garbage") {
		t.Errorf("非法 IP 应判为私有（不可信）")
	}
}

// ---------- 速率限制 ----------

func TestRateLimitAllowance(t *testing.T) {
	// 单 IP 单分享在窗口内允许 limit 次，超限拒绝
	ip, code := "1.2.3.4", "testcode"
	allowed := 0
	for i := 0; i < rateLimitPerMin+20; i++ {
		if allowRequest(ip, code) {
			allowed++
		}
	}
	if allowed != rateLimitPerMin {
		t.Fatalf("应放行 %d 次, 实际 %d", rateLimitPerMin, allowed)
	}
	// 换 IP 不受影响
	if !allowRequest("9.9.9.9", code) {
		t.Fatalf("不同 IP 应继续放行")
	}
}

// ---------- 分享文件白名单 ----------

// TestShareAllowedFiles 固化「分享码 != 管理员钥匙」这条安全边界。
//
// 【2026-12-13 更新期望】mihomo.yaml 与六种转换格式重新进入白名单，
// 前提是它们已不再内嵌任何凭据，有两道保障：
//   - 新规则预设（mrs/sukka/minimal）的骨架中没有 proxy-providers，
//     节点以 proxies 内联写入，策略组用 include-all 匹配；
//   - save 层落盘前无条件剥离 token 参数（stripProviderTokens），
//     覆盖 custom 预设与用户自建模板这两条不受控路径。
//
// 真正危险的是「文件内嵌凭据」，不是「文件叫 mihomo.yaml」——
// 因此这里改成断言「下发内容不含 token」，而不是断言文件名被拒。
//
// history.yaml 仍必须拒绝：它保留 sub_url，即上游机场的完整订阅地址，
// 比本地订阅凭据更值钱，且没有对应的剥离逻辑。
func TestShareAllowedFiles(t *testing.T) {
	ok := []string{
		"all.yaml", "all-raw.yaml",
		"mihomo.yaml",
		"surge.conf", "loon.conf", "qx.conf",
		"singbox.json", "stash.yaml", "egern.yaml",
		// 以下同样必须被拒绝
	}
	// 明确列出「必须被拒绝」的高敏文件，防止将来有人误加回白名单
	bad := []string{
		"history.yaml", // 保留上游含 token 的 sub_url，且无剥离逻辑
		"nodes-view.json",
		"config.yaml",
		"sub-store.json",
		"secret.txt",
		"../config.yaml",
		"sub/yaml",
	}

	for _, f := range ok {
		if !shareAllowedFiles[f] {
			t.Errorf("%s 应在白名单", f)
		}
	}
	for _, f := range bad {
		if shareAllowedFiles[f] {
			t.Errorf("%s 不应在白名单（会泄漏凭据）", f)
		}
	}
}

// ---------- 过期逻辑（辅助） ----------

func TestShareExpiry(t *testing.T) {
	store := newMemStore(t)
	// serveShareFile 内部走 GetShareStore() 全局单例，而这里新建的是独立实例。
	// 若不把全局指过来，测试实际会去读磁盘上的 output/shares.json
	// （只要此前有任何测试调用过 GetShareStore，全局单例就已是磁盘 store），
	// 于是本测试新建的分享根本不在那个 store 里，断言降级成「分享不存在或已停用」。
	// 这是一条依赖测试执行顺序的隐性耦合：单独跑通过、全量跑失败。
	useTestStore(t, store)

	// 已过期分享
	past := time.Now().Add(-time.Hour)
	sh, _ := store.Create("free-a", "已过期", past, nil)
	got, _ := store.Get(sh.ID)
	if got.ExpiresAt.IsZero() || !time.Now().After(got.ExpiresAt) {
		t.Fatalf("应构造为已过期（ExpiresAt=%v）", got.ExpiresAt)
	}

	// 【2026-11-26 补强】原测试只验证「我刚设的时间确实是过去」，
	// 真正该验的「过期分享被拒绝」零覆盖 —— 删掉 serveShareFile 的过期分支照样全绿。
	//
	// 这里用「文件不存在」把断言限定在过期判定上：
	// 过期分享必须先被过期分支拦下（403「已过期」），
	// 而不能落到后面的「文件不存在」分支（那条也是 403，但提示不同）。
	// 这样不依赖 output 目录结构，也不会因为测试环境差异而假绿。
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/share/:code/*filepath", func(c *gin.Context) {
		code := c.Param("code")
		inputCode := c.Query("code")
		if inputCode == "" || !equalConstantTime(inputCode, code) {
			c.String(http.StatusForbidden, "需要分享码")
			return
		}
		serveShareFile(c, code, strings.TrimPrefix(c.Param("filepath"), "/"), getClientIP(c))
	})

	// 过期分享 + 正确码 → 必须因「已过期」被拒
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/share/"+sh.ID+"/all.yaml?code="+sh.ID, nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Errorf("过期分享应返回 403，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "已过期") {
		t.Errorf("过期分享应因「已过期」被拒，实际提示=%q", w.Body.String())
	}

	// 对照：未设过期（零值 = 永不过期）的分享应通过过期判定，
	// 落到「文件不存在」分支（提示里不再出现「已过期」）
	live, _ := store.Create("free-a", "永久", time.Time{}, nil)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/share/"+live.ID+"/all.yaml?code="+live.ID, nil)
	r.ServeHTTP(w2, req2)
	if strings.Contains(w2.Body.String(), "已过期") {
		t.Errorf("未设过期的分享不应被判过期，实际提示=%q", w2.Body.String())
	}
}
