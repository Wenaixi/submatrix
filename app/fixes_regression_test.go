package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"
)

// 本文件是 2026-11-26 黑白盒测试修复的回归护栏。
// 每条测试对应 .blackbox/FINDINGS.md 里的一个编号。

// ---------- H-1b / H-1c：配置写入五道闸 ----------

// TestUpdateConfigRejectsEmptyContent 覆盖 H-1b：
// 空 content 在 YAML 里是合法文档，若放行会把整份配置写成 0 字节。
func TestUpdateConfigRejectsEmptyContent(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	original := "api-key: 'test-key'\nlisten-port: ':8199'\ngroups: []\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0o644); err != nil {
		t.Fatalf("准备配置文件失败: %v", err)
	}

	app := &App{configPath: cfgPath}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/config", app.updateConfig)

	for _, tc := range []struct {
		name string
		body string
	}{
		{"空字符串", `{"content":""}`},
		{"仅空白", `{"content":"   \n  "}`},
		{"缺字段", `{}`},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: 期望 400，实际 %d，body=%s", tc.name, w.Code, w.Body.String())
			continue
		}
		// 关键断言：磁盘内容必须一字未动
		got, _ := os.ReadFile(cfgPath)
		if string(got) != original {
			t.Errorf("%s: 磁盘配置被改动，期望保持不变\ngot=%q", tc.name, string(got))
		}
	}
}

// TestUpdateConfigRejectsInvalidYAML 覆盖 H-1c：
// 非法 YAML 写入磁盘后，下次启动解析失败、进程退出，且无自动回滚。
func TestUpdateConfigRejectsInvalidYAML(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	original := "api-key: 'test-key'\ngroups: []\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0o644); err != nil {
		t.Fatalf("准备配置文件失败: %v", err)
	}

	app := &App{configPath: cfgPath}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/config", app.updateConfig)

	bad := `{"content":"groups: [ { name: bad, urls: [ unclosed\n"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(bad))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("非法 YAML 期望 400，实际 %d，body=%s", w.Code, w.Body.String())
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != original {
		t.Errorf("非法 YAML 被写进磁盘，期望保持不变\ngot=%q", string(got))
	}
}

// TestUpdateConfigRejectsOversizedBody 覆盖 H-1b 的大输入分支：
// 10MB 内容曾被原样写入，重启后服务即以默认配置启动、所有分组消失。
func TestUpdateConfigRejectsOversizedBody(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	original := "api-key: 'test-key'\n"
	if err := os.WriteFile(cfgPath, []byte(original), 0o644); err != nil {
		t.Fatalf("准备配置文件失败: %v", err)
	}

	app := &App{configPath: cfgPath}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/config", app.updateConfig)

	// 超过 maxConfigBodyBytes 的请求体
	huge := strings.Repeat("A", maxConfigBodyBytes+1024)
	body, _ := json.Marshal(map[string]string{"content": huge})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusRequestEntityTooLarge && w.Code != http.StatusBadRequest {
		t.Errorf("超限请求体期望 413 或 400，实际 %d", w.Code)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != original {
		t.Errorf("超限内容被写进磁盘，期望保持不变\ngot=%q", string(got))
	}
}

// TestUpdateConfigCreatesBackup 验证写入前留了备份（H-1c 的兜底前提）。
func TestUpdateConfigCreatesBackup(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("api-key: 'old-key'\ngroups: []\n"), 0o644); err != nil {
		t.Fatalf("准备配置文件失败: %v", err)
	}

	app := &App{configPath: cfgPath}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/config", app.updateConfig)

	valid := `{"content":"api-key: 'new-key'\ngroups: []\n"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(valid))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("合法配置期望 200，实际 %d，body=%s", w.Code, w.Body.String())
	}

	matches, _ := filepath.Glob(cfgPath + ".bak.*")
	if len(matches) == 0 {
		t.Fatal("期望生成 config.yaml.bak.<时间戳> 备份，实际没有")
	}
	// 备份内容必须是写入前的旧内容
	raw, _ := os.ReadFile(matches[0])
	if !strings.Contains(string(raw), "old-key") {
		t.Errorf("备份内容应是写入前的旧配置，实际=%q", string(raw))
	}
}

// TestLoadConfigRecoversFromBackup 覆盖 H-1c 的兜底：
// 配置文件已损坏时，loadConfig 应能从备份恢复并成功返回。
func TestLoadConfigRecoversFromBackup(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	// 造一份可用备份，再把主文件写坏
	good := "api-key: 'recovered-key'\ngroups: []\n"
	if err := os.WriteFile(cfgPath+".bak.20260101-000000", []byte(good), 0o644); err != nil {
		t.Fatalf("准备备份失败: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte("groups: [ { unclosed\n"), 0o644); err != nil {
		t.Fatalf("准备损坏配置失败: %v", err)
	}

	app := &App{configPath: cfgPath}
	if err := app.loadConfig(); err != nil {
		t.Fatalf("期望从备份恢复成功，实际报错: %v", err)
	}

	got, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(got), "recovered-key") {
		t.Errorf("磁盘配置应已恢复为备份内容，实际=%q", string(got))
	}
	// 损坏现场应被留档
	corrupts, _ := filepath.Glob(cfgPath + ".corrupt.*")
	if len(corrupts) == 0 {
		t.Error("期望保留损坏文件为 .corrupt.<时间戳>，实际没有")
	}
}

// TestRecoverLockedAbortsWhenDiskConfigValid 覆盖 app-core-2：
// loadConfig 在锁外读到损坏内容后，并发保存可能已把合法配置写回磁盘。
// 锁内必须重读复查：已经可解析就放弃自愈，绝不能把刚保存的配置归档、
// 再用更旧的备份覆盖它。
func TestRecoverLockedAbortsWhenDiskConfigValid(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	// 模拟并发保存刚写好的合法配置
	valid := "api-key: 'fresh-key'\ngroups: []\n"
	if err := os.WriteFile(cfgPath, []byte(valid), 0o644); err != nil {
		t.Fatalf("准备配置失败: %v", err)
	}

	app := &App{configPath: cfgPath}
	// 轮询者手里那份「解析失败的旧内容」对应的备份
	raw := []byte("api-key: 'stale-backup-key'\ngroups: []\n")
	corruptPath := cfgPath + ".corrupt.20260101-000000"

	recovered, err := app.recoverLocked(corruptPath, raw)
	if err != nil {
		t.Fatalf("放弃自愈不应返回错误，实际: %v", err)
	}
	if recovered {
		t.Fatal("磁盘上已是合法配置，不应执行自愈")
	}

	got, _ := os.ReadFile(cfgPath)
	if string(got) != valid {
		t.Errorf("合法配置被改动，期望=%q 实际=%q", valid, string(got))
	}
	if _, statErr := os.Stat(corruptPath); !os.IsNotExist(statErr) {
		t.Errorf("不应产生 .corrupt 归档，实际存在: %s", corruptPath)
	}
}

// TestRecoverLockedStillRecoversCorruptDisk 覆盖另一分支：
// 锁内复查发现磁盘仍是损坏内容时，照常改名留档并写回备份。
func TestRecoverLockedStillRecoversCorruptDisk(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	broken := "groups: [ { unclosed\n"
	if err := os.WriteFile(cfgPath, []byte(broken), 0o644); err != nil {
		t.Fatalf("准备损坏配置失败: %v", err)
	}

	app := &App{configPath: cfgPath}
	raw := []byte("api-key: 'backup-key'\ngroups: []\n")
	corruptPath := cfgPath + ".corrupt.20260101-000001"

	recovered, err := app.recoverLocked(corruptPath, raw)
	if err != nil {
		t.Fatalf("自愈失败: %v", err)
	}
	if !recovered {
		t.Fatal("磁盘仍是损坏配置，应执行自愈")
	}

	got, _ := os.ReadFile(cfgPath)
	if string(got) != string(raw) {
		t.Errorf("配置应已写回备份内容，实际=%q", string(got))
	}
	archived, readErr := os.ReadFile(corruptPath)
	if readErr != nil {
		t.Fatalf("损坏现场应被留档: %v", readErr)
	}
	if string(archived) != broken {
		t.Errorf("留档内容应是原损坏内容，实际=%q", string(archived))
	}
}

// ---------- M-3：Windows 保留设备名 ----------

func TestValidateGroupName(t *testing.T) {
	restoreConfigForTest(t)
	cases := []struct {
		name  string
		input string
		want  string // 空串表示应通过
	}{
		{"正常名", "free-a", ""},
		{"数字下划线", "group_1", ""},
		{"空名", "", "组名不能为空"},
		{"带斜杠", "a/b", "组名只能包含字母、数字、下划线、连字符: a/b"},
		{"带空格", "a b", "组名只能包含字母、数字、下划线、连字符: a b"},
		{"路径穿越", "../evil", "组名只能包含字母、数字、下划线、连字符: ../evil"},
		{"保留名 CON", "CON", "组名不能使用 Windows 保留设备名: CON"},
		{"保留名小写 con", "con", "组名不能使用 Windows 保留设备名: con"},
		{"保留名 NUL", "NUL", "组名不能使用 Windows 保留设备名: NUL"},
		{"保留名 COM1", "COM1", "组名不能使用 Windows 保留设备名: COM1"},
		{"非保留名 COM0", "COM0", ""},
		{"含 CON 但不全等", "my-CON", ""},
	}
	for _, tc := range cases {
		got := validateGroupName(tc.input)
		if got != tc.want {
			t.Errorf("%s: validateGroupName(%q) = %q, 期望 %q", tc.name, tc.input, got, tc.want)
		}
	}
}

// ---------- H-2：加密分享不回显密码 ----------

func TestSubShareCookieValueDoesNotLeakPassword(t *testing.T) {
	restoreConfigForTest(t)
	password := "BB-PASS-2026"
	v := subShareCookieValue(password)

	if strings.Contains(v, password) {
		t.Fatalf("Cookie 值不得包含明文密码，实际=%q", v)
	}
	if len(v) != 32 {
		t.Errorf("Cookie 值应为 16 字节十六进制（32 字符），实际长度 %d", len(v))
	}
	// 同一密码必须稳定，否则验证永远失败
	if subShareCookieValue(password) != v {
		t.Error("同一密码应产生相同摘要")
	}
	// 不同密码必须不同
	if subShareCookieValue("other") == v {
		t.Error("不同密码不应产生相同摘要")
	}
}

// ---------- 免费回归：原子写 ----------

func TestWriteFileAtomicReplacesContent(t *testing.T) {
	restoreConfigForTest(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "target.txt")

	if err := writeFileAtomic(path, []byte("v1"), 0o644); err != nil {
		t.Fatalf("首次写入失败: %v", err)
	}
	if err := writeFileAtomic(path, []byte("v2"), 0o644); err != nil {
		t.Fatalf("覆盖写入失败: %v", err)
	}

	got, _ := os.ReadFile(path)
	if string(got) != "v2" {
		t.Errorf("期望 v2，实际 %q", string(got))
	}
	// 临时文件不得残留
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Error("临时文件未清理")
	}
}

// TestSubInfoNextResetUsesClampedInterval 锁定订阅信息的间隔口径（AC-05）：
// 调度器把 CheckInterval <=0 钳到 2880、<=60 钳到 60，/sub-info 的
// expire/next_reset 必须用同一钳制后口径，否则客户端看到的
// 重置时间与真实下次检测对不上。
func TestSubInfoNextResetUsesClampedInterval(t *testing.T) {
	restoreConfigForTest(t)
	oldEnd := check.GetCheckEndTime()
	t.Cleanup(func() { check.SetCheckEndTime(oldEnd) })
	check.SetCheckEndTime(time.Time{})

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		interval int
		want     time.Duration
	}{
		{0, 2880 * time.Minute},
		{-5, 2880 * time.Minute},
		{5, 60 * time.Minute},
		{60, 60 * time.Minute},
		{2880, 2880 * time.Minute},
	}
	for _, tc := range cases {
		config.Store(&config.Config{CheckInterval: tc.interval})
		got := calcNextResetTime(now)
		if want := now.Add(tc.want); !got.Equal(want) {
			t.Errorf("CheckInterval=%d 时期望下次重置 %v，实际 %v", tc.interval, want, got)
		}
	}
}

// TestSavePortsToYAMLFailureRollsBackMemory 锁定端口写盘失败回滚（AC-02）：
// SetPorts 写盘失败必须回滚内存两字段并 return error。
// 此前内存先改、写盘失败只记 Warn，结果进程在新端口跑、重启回旧端口，
// 且调用方收不到失败信号。
func TestSavePortsToYAMLFailureRollsBackMemory(t *testing.T) {
	restoreConfigForTest(t)
	config.Store(&config.Config{ListenPort: ":8199", SubStorePort: ":8299"})
	dir := t.TempDir()
	app := &App{configPath: filepath.Join(dir, "missing-dir", "config.yaml")}

	if err := app.SetPorts("18080", "18299"); err == nil {
		t.Fatal("配置文件不可达时 SetPorts 必须返回 error")
	}
	if config.Current().ListenPort != ":8199" || config.Current().SubStorePort != ":8299" {
		t.Errorf("写盘失败后内存端口必须回滚，实际 ListenPort=%q SubStorePort=%q",
			config.Current().ListenPort, config.Current().SubStorePort)
	}
}

// TestConfigWritesAreSerialized 锁定配置写锁覆盖读-改-写整段（AC-01，真丢更新断言）：
// 两个写者各改不同顶层键并发执行：写者一经 persistGeneratedSecret 写
// api-key（空值填生成值），写者二经 persistGeneratedSecret 写
// subscription-key。两条改动必须都在最终文件里。
//
// 为什么必须删锁能红：无锁时两边各读同一份底稿、只改自己那一行再整份写回，
// 后写者必然覆盖先写者那一行 —— 必然丢一个字段。这里循环并发 20 轮放大
// 交错窗口（读到写之间隔着备份+原子写，窗口足够宽），无锁时几乎必红；
// 有锁时两段串行，第二位读到的是第一位写后的原文，两字段恒齐。
//
// 注：这里刻意不用 savePortsToYAML 做第二写者——它的 replaceLinePortNum
// 对带引号端口值（':8199' 形态）替换不命中，是既有行为，不在本条断言范围。
func TestConfigWritesAreSerialized(t *testing.T) {
	restoreConfigForTest(t)
	for iter := 0; iter < 20; iter++ {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		seed := "api-key: ''\nsubscription-key: ''\nlisten-port: ':8199'\ngroups: []\n"
		if err := os.WriteFile(cfgPath, []byte(seed), 0o644); err != nil {
			t.Fatalf("iter=%d 准备配置文件失败: %v", iter, err)
		}
		app := &App{configPath: cfgPath}
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			app.persistGeneratedSecret("GENERATED-API-KEY-xyz", ensureAPIKeyPersisted)
		}()
		go func() {
			defer wg.Done()
			<-start
			app.persistGeneratedSecret("GENERATED-SUB-KEY-xyz", ensureSubscriptionKeyPersisted)
		}()
		close(start)
		wg.Wait()

		got, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("iter=%d 读取最终配置失败: %v", iter, err)
		}
		s := string(got)
		var probe map[string]any
		if err := yaml.Unmarshal(got, &probe); err != nil {
			t.Fatalf("iter=%d 最终配置应能解析，错误=%v，内容=%q", iter, err, s)
		}
		if !strings.Contains(s, "GENERATED-API-KEY-xyz") {
			t.Fatalf("iter=%d 丢更新：api-key 写入丢失（两写者各持底稿互覆），最终=%q", iter, s)
		}
		if !strings.Contains(s, "GENERATED-SUB-KEY-xyz") {
			t.Fatalf("iter=%d 丢更新：subscription-key 写入丢失，最终=%q", iter, s)
		}
	}
}
