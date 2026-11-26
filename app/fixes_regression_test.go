package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 本文件是 2026-11-26 黑白盒测试修复的回归护栏。
// 每条测试对应 .blackbox/FINDINGS.md 里的一个编号。

// ---------- H-1b / H-1c：配置写入五道闸 ----------

// TestUpdateConfigRejectsEmptyContent 覆盖 H-1b：
// 空 content 在 YAML 里是合法文档，若放行会把整份配置写成 0 字节。
func TestUpdateConfigRejectsEmptyContent(t *testing.T) {
	restoreGlobalConfig(t)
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
	restoreGlobalConfig(t)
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
	restoreGlobalConfig(t)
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
	restoreGlobalConfig(t)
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
	restoreGlobalConfig(t)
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

// ---------- M-3：Windows 保留设备名 ----------

func TestValidateGroupName(t *testing.T) {
	restoreGlobalConfig(t)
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
	restoreGlobalConfig(t)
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
	restoreGlobalConfig(t)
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
