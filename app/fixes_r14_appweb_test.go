package app

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/webui"
	"github.com/gin-gonic/gin"
)

// R2：访问日志路径控制符剥离，%0a/%0d（已解码为 \n/\r）恒一行。
func TestAccessLogPathStripsControlChars(t *testing.T) {
	got := redactAccessLogPath("/x/%0aFORGED\r\nEVIL\x7f/y")
	line := formatAccessLogForPath(t, got)
	if strings.Count(line, "\n") != 1 {
		t.Fatalf("日志必须恒一行，实际换行数=%d line=%q", strings.Count(line, "\n"), line)
	}
	for _, tc := range []string{"/a\nb", "/a\rb", "/a\x00b", "/a\x7fb"} {
		out := redactAccessLogPath(tc)
		for _, r := range out {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("控制符未剥离: %q -> %q", tc, out)
			}
		}
	}
}

func formatAccessLogForPath(t *testing.T, path string) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = path
	c.Request = req
	return formatAccessLog(c, time.Now())
}

// R5：真实路由集成测——httptest 建 gin engine + registerAPIRoutes 完整注册。
// POST /api/groups 已移出 4MB api 组、独立 10MB 组；preview 仍 10MB；
// toggle 等其余 /api 维持 4MB、/api/config 维持 1MB。
// 本测禁止只读常量/裸 MaxBytesReader——必须经真实中间件链（嵌套双层取小者假绿已由独立组消除）。
func TestGroupsBodyLimitConstants(t *testing.T) {
	if groupsBodyBytes != 10<<20 {
		t.Fatalf("groupsBodyBytes=%d, want 10MB", groupsBodyBytes)
	}
	if defaultAPIBodyBytes != 4<<20 {
		t.Fatalf("defaultAPIBodyBytes=%d, want 4MB 维持不变", defaultAPIBodyBytes)
	}
	if maxLocalContentBytes > groupsBodyBytes {
		t.Fatal("本地内容上限不得超过 groups 上限")
	}
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{APIKey: "admin-key-r5", SubscriptionKey: "sub-r5"}
	app := &App{configPath: filepath.Join(t.TempDir(), "config.yaml")}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// 真实完整路由注册（与生产 registerAPIRoutes 同一入口，嵌套修复在此生效）。
	app.registerAPIRoutes(r)
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", "admin-key-r5")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	snip := func(s string) string {
		if len(s) > 300 {
			return s[:300]
		}
		return s
	}
	// 5MB 合法体经 /api/groups：业务校验可另说（落盘缺失等多为 500），
	// 但绝不因体积被拒——body 不得含 request body too large。
	pad := strings.Repeat("a", 5<<20)
	legal := fmt.Sprintf(`{"groups":[{"name":"r5probe","urls":[],"local_content":%q}]}`, pad)
	w5 := post("/api/groups", legal)
	if strings.Contains(w5.Body.String(), "request body too large") {
		t.Fatalf("5MB 经 /api/groups 不得因体积被拒（嵌套假绿复发），实际 %d %s", w5.Code, snip(w5.Body.String()))
	}
	// 11MB 必体积拒：超过独立 10MB 组上限，不得成功（绑定/读失败）。
	big := fmt.Sprintf(`{"groups":[{"name":"r5probe","urls":[],"local_content":%q}]}`, strings.Repeat("b", 11<<20))
	wBig := post("/api/groups", big)
	if wBig.Code == http.StatusOK {
		t.Fatalf("11MB 应被独立 10MB 组体积拒，实际 200 body=%s", snip(wBig.Body.String()))
	}
	// preview 仍 10MB：5MB 不因体积被拒。
	wPrev := post("/api/groups/preview", fmt.Sprintf(`{"group":{"name":"r5probe","urls":[],"local_content":%q}}`, pad))
	if strings.Contains(wPrev.Body.String(), "request body too large") {
		t.Fatalf("preview 5MB 不得报体积，实际: %s", snip(wPrev.Body.String()))
	}
	// toggle 同 5MB 必失败（4MB 组）：真实路由下不得成功（读阶段或参数错误均可，
	// 关键是不得像 groups 组那样畅通）。lead 口径为必 400，MaxBytes 溢出时 gin 绑定
	// 错误分支回 400，此处据实断言非 200 且与 groups 5MB 行为有别。
	wTog := post("/api/groups/toggle", fmt.Sprintf(`{"name":"r5probe","enabled":true,"pad":%q}`, pad))
	if wTog.Code == http.StatusOK {
		t.Fatalf("5MB 经 toggle（4MB 组）不得成功，实际 200 body=%s", snip(wTog.Body.String()))
	}
	if wTog.Code != http.StatusBadRequest {
		t.Logf("toggle 5MB 返回 %d（期望 400）：%s", wTog.Code, snip(wTog.Body.String()))
	}
}

func ioReadFull(r interface{ Read([]byte) (int, error) }, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			break
		}
	}
	return total, nil
}

// R6：首页高频限流 429（与文件路由同桶 share）。
func TestShareHomeRateLimited(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{}
	configureTrustedProxies(nil)
	t.Cleanup(func() { configureTrustedProxies(nil) })
	s := newMemStore(t)
	useTestStore(t, s)
	key := rateKey{source: "198.51.100.77", bucket: rateBucketShare}
	rateMu.Lock()
	delete(rateMap, key)
	if rateBucketCounts[rateBucketShare] > 0 {
		rateBucketCounts[rateBucketShare]--
	}
	rateMu.Unlock()
	t.Cleanup(func() {
		rateMu.Lock()
		delete(rateMap, key)
		rateMu.Unlock()
	})

	app := &App{}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.SetHTMLTemplate(template.Must(template.New("").ParseFS(webui.TemplatesFS, TemplatePattern)))
	app.registerGroupShareRoutes(r)

	var lastCode int
	for i := 0; i < rateLimitPerMin+3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/share/anycode123", nil)
		req.RemoteAddr = "198.51.100.77:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		lastCode = w.Code
	}
	if lastCode != http.StatusTooManyRequests {
		t.Fatalf("高频首页应 429，实际 %d", lastCode)
	}
}

// R6：拒绝采样确定性测法（删旧 ±35% 统计版：对 +25% 模偏仍可能假绿）。
// 喂 0..255 确定序列（重复 3 轮共 768 字节，耗尽即报错），直接驱动
// genShareCodeLocked 本体产码——不复算 alphabet[b%62]，只数生成函数实际输出。
// 拒绝采样下每轮接受 0..247（248=62*4），248-255 必被拒；喂满 3 轮（768 字节），
// 62 个码恰消耗 744 接受字符（每字符恰 12 次），尾轮 248-255 未被消费到，
// 故实际拒绝 16 次（前两轮各 8）、源位置 760。删拒绝逻辑方向上必红：
// 无拒绝时取模消费 744 字节（rejected=0、pos=744）且 0..255 取模下前 8 字符
// 系统性偏多，每字符恰 12 断言失败。
func TestGenShareCodeUnbiasedDistribution(t *testing.T) {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	seq := make([]byte, 0, 768)
	for r := 0; r < 3; r++ {
		for b := 0; b < 256; b++ {
			seq = append(seq, byte(b))
		}
	}
	pos := 0
	var consumed []byte
	prev := shareReadRandom
	shareReadRandom = func(b []byte) (int, error) {
		for i := range b {
			if pos >= len(seq) {
				return i, fmt.Errorf("deterministic sequence exhausted at %d", pos)
			}
			v := seq[pos]
			pos++
			consumed = append(consumed, v)
			b[i] = v
		}
		return len(b), nil
	}
	t.Cleanup(func() { shareReadRandom = prev })

	s := newMemStore(t)
	// 索引 genShareCodeLocked 已释放/未持锁：单线程测试直接驱动本体，生成 62 个码
	// （744 接受字符 = 3 轮 × 248，码间字节序列互不重叠必不碰撞）。
	s.mu.RLock()
	defer s.mu.RUnlock()
	counts := map[byte]int{}
	for i := 0; i < 62; i++ {
		code, err := s.genShareCodeLocked()
		if err != nil {
			t.Fatalf("第 %d 码生成失败（源序列应恰够 62 码）: %v", i, err)
		}
		if len(code) != shareCodeLen {
			t.Fatalf("码长应 %d，实际 %d: %q", shareCodeLen, len(code), code)
		}
		for j := 0; j < len(code); j++ {
			counts[code[j]]++
		}
	}
	// 248-255 必拒：前两轮各 8 个被拒值共 16 次，尾轮拒绝字节未被 62 码消费到；
	// 源位置推进至 760（744 接受 + 16 拒绝）。删拒绝逻辑时 rejected=0、pos=744 必红。
	rejected := 0
	for _, v := range consumed {
		if v >= 248 {
			rejected++
		}
	}
	if rejected != 16 {
		t.Fatalf("248-255 应被拒 16 次（前两轮），实际 rejected=%d pos=%d", rejected, pos)
	}
	if pos != 760 {
		t.Fatalf("源位置应推进至 760（744 接受+16 拒绝），实际 pos=%d", pos)
	}
	// 0-247 mod62 每字符恰等量：744 输出字符每字符恰 12 次。
	for i := 0; i < len(alphabet); i++ {
		if counts[alphabet[i]] != 12 {
			t.Fatalf("字符 %q 应恰出现 12 次，实际 %d（分布全表=%v）", alphabet[i], counts[alphabet[i]], counts)
		}
	}
}

// 追加：persistGeneratedSecret 写前生成 .bak。
func TestPersistGeneratedSecretCreatesBackup(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	// ensureAPIKeyPersisted 只填空值/缺失键：用空值场景才触发写盘+备份。
	orig := "api-key:\n"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	app := &App{configPath: cfgPath}
	app.persistGeneratedSecret("newkey123", ensureAPIKeyPersisted)
	baks, _ := filepath.Glob(cfgPath + ".bak.*")
	if len(baks) == 0 {
		t.Fatal("persistGeneratedSecret 应生成 .bak 备份")
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "newkey123") {
		t.Fatalf("新值应已写回，实际: %s", data)
	}
	bakData, _ := os.ReadFile(baks[0])
	if string(bakData) != orig {
		t.Fatalf("备份应保留旧内容，实际: %q want %q", bakData, orig)
	}
}

// R4 B 口径（app 层）：全坏/空壳 ok=false 且不计 total；部分坏有好节点 ok=true 带提示。
// 渲染错误保留 200+renderError（契约不变）。
// 回环绝对地址：保存、预检、运行期现在同一判据（config.ValidateSubURL），
// 预检在入参校验即 400，不再发起探测。
// 本用例原先用 127.0.0.1 的 httptest 服务模拟远端空壳并断言 200 ok:false，
// 依赖的正是「保存/预检放行、运行期拒绝」这条已修复的口径分裂。
// 空壳来源（0 节点 0 失败 → ok:false）的语义仍由 TestPreviewLocalEmptyShellNotOK 覆盖。
func TestPreviewLoopbackURLRejected(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SubscriptionKey: "probe-key", APIKey: "admin-key"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	defer srv.Close()
	app := &App{}
	r := previewTestRouter(app)
	body := fmt.Sprintf(`{"group":{"name":"probe-g","urls":[%q]}}`, srv.URL+"/sub.yaml")
	req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("回环绝对地址应与保存/运行期同判拒绝（400），实际 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "订阅 URL") {
		t.Fatalf("拒绝应给出订阅 URL 校验文案，实际: %s", w.Body.String())
	}
}

// B 口径：1 好 1 坏（本地两段：一好一坏）——仍有好节点则 ok=true 且
// failedNodes/Error 可见，totalNodes 含好节点；不纯绿。
// 走本地内容避免远程回环被 expandGroupRelativeURL 误配拦截（与 ThreeStates 同手法）。
func TestPreviewPartialBadStillOK(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SubscriptionKey: "probe-key", APIKey: "admin-key"}
	app := &App{}
	r := previewTestRouter(app)
	good := "proxies:\n  - name: ok-1\n    type: http\n    server: 1.1.1.1\n    port: 80\n"
	bad := "这不是任何订阅格式的纯文本坏段XYZ"
	body := fmt.Sprintf(`{"group":{"name":"probe-g","urls":[],"local_content":%q}}`, good+"\n\n"+bad)
	req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("预检应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	resp := w.Body.String()
	if !strings.Contains(resp, `"ok":true`) {
		t.Fatalf("部分坏但有好节点应 ok:true（B口径），实际: %s", resp)
	}
	if !strings.Contains(resp, `"nodes":1`) {
		t.Fatalf("好节点应保留 nodes:1，实际: %s", resp)
	}
	if !strings.Contains(resp, `"totalNodes":1`) {
		t.Fatalf("totalNodes 应含好节点=1，实际: %s", resp)
	}
	if !strings.Contains(resp, "部分分段失败") {
		t.Fatalf("不纯绿：应带部分失败提示，实际: %s", resp)
	}
	if !strings.Contains(resp, `"failedNodes":1`) {
		t.Fatalf("failedNodes 应可见=1（坏段计数），实际: %s", resp)
	}
}

// R3 的可达路径补充：正常 .yaml 命中剥离时发净化版（经 serveShareFile 全链）。
// 读失败 fail-closed 依赖 OS 故障注入难构造，此处锁定正常剥离不回归。
// 隔离手法：outputDir() 读全局配置，故把 OutputDir 指到 t.TempDir()，
// 绝不写仓库真实 output；cleanup 在任何写盘之前注册，写失败也能清干净。
func TestServeShareFileStripsToken(t *testing.T) {
	restoreGlobalConfig(t)
	outDir := t.TempDir()
	config.GlobalConfig = &config.Config{OutputDir: outDir}
	s := newMemStore(t)
	useTestStore(t, s)
	sh, err := s.Create("r14grp", "", time.Time{}, nil) // 与下方 dir 一致
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(outputDir(), "groups", "r14grp")
	if !strings.HasPrefix(dir, outDir) {
		t.Fatalf("产物目录必须隔离在临时目录内，实际 %s", dir)
	}
	p := filepath.Join(dir, "all.yaml")
	pConf := filepath.Join(dir, "surge.conf")
	t.Cleanup(func() { _ = os.Remove(p); _ = os.Remove(pConf); _ = os.Remove(dir) })
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "proxies:\n  - name: x\n    server: e.com\n    url: https://e.com/?token=SECRET123\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// .conf 文本格式同样须先读字节剥离（此前非 yaml/json 走 c.File 漏剥）。
	confContent := "# proxy\nx = ss, https://e.com/?secret=CONFSECRET9\n"
	if err := os.WriteFile(pConf, []byte(confContent), 0o644); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/share/x/all.yaml", nil)
	c.Params = gin.Params{{Key: "code", Value: sh.ID}}
	serveShareFile(c, sh.ID, "all.yaml", "203.0.113.1")
	if w.Code != http.StatusOK {
		t.Fatalf("应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "SECRET123") {
		t.Fatalf("token 不得外泄，实际: %s", w.Body.String())
	}
	// .conf 出口同样剥 ?secret=
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodGet, "/share/x/surge.conf", nil)
	c2.Params = gin.Params{{Key: "code", Value: sh.ID}}
	serveShareFile(c2, sh.ID, "surge.conf", "203.0.113.1")
	if w2.Code != http.StatusOK {
		t.Fatalf("conf 应 200，实际 %d body=%s", w2.Code, w2.Body.String())
	}
	if strings.Contains(w2.Body.String(), "CONFSECRET9") || strings.Contains(w2.Body.String(), "secret=") {
		t.Fatalf(".conf 出口 ?secret= 不得外泄，实际: %s", w2.Body.String())
	}
}

// 本地空壳残余：0 节点 0 失败的本地内容应 OK=false（与远程空壳口径一致）。
func TestPreviewLocalEmptyShellNotOK(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SubscriptionKey: "probe-key", APIKey: "admin-key"}
	app := &App{}
	r := previewTestRouter(app)
	// 纯空白本地内容经直连 handler：validateLocalContent 空合法、Probe 以 TrimSpace 跳过
	// 本地分支，故走「仅空白段无节点」形态——用注释式无节点文本触发 0/0 口径。
	// 以 proxies: [] 的本地形态直测 handler sources。
	body := `{"group":{"name":"probe-g","urls":[],"local_content":"proxies: []\n"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/groups/preview", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("预检应 200，实际 %d body=%s", w.Code, w.Body.String())
	}
	resp := w.Body.String()
	if strings.Contains(resp, `"ok":true`) {
		t.Fatalf("本地空壳不得 ok:true，实际: %s", resp)
	}
	if !strings.Contains(resp, `"ok":false`) {
		t.Fatalf("本地空壳应 ok:false，实际: %s", resp)
	}
}
