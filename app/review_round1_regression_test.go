package app

// 本文件锁定第 1 轮审查循环里已多数确认的缺陷（范围：app 包）。
// 每条用例都对应一个「修复前必然 panic / 失败 / 产出非法 YAML」的输入，
// 而不是修复后仍然成立的现状断言。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// ---------- ac-P1：shares.json / share_stats.json 含 null 元素 ----------

// JSON 语法合法但元素为 null 时，[]*Share / []*ShareStats 会得到 nil 指针。
// 修复前 s.shares[sh.ID] 与 st.IPHistory 直接解引用 panic（进程起不来）；
// 修复后与解析失败同路径：整份文件改名保留现场，进入只读降级。
func TestShareStoreLoadNullEntriesDegradesReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name string
		file string
	}{
		{"shares.json", "shares.json"},
		{"share_stats.json", "share_stats.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			s := &ShareStore{
				shares:    make(map[string]*Share),
				stats:     make(map[string]*ShareStats),
				path:      filepath.Join(dir, "shares.json"),
				statsPath: filepath.Join(dir, "share_stats.json"),
			}
			target := s.path
			if tc.file == "share_stats.json" {
				target = s.statsPath
			}
			if err := os.WriteFile(target, []byte("[null]"), 0o600); err != nil {
				t.Fatalf("准备含 null 的文件失败: %v", err)
			}

			buf := captureSlog(t)
			s.load() // 修复前这里 panic

			if !s.loadFailed {
				t.Fatal("含 null 元素必须进入只读降级（loadFailed=true）")
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Fatalf("非法文件必须改名保留现场，实际仍存在: err=%v", err)
			}
			if !strings.Contains(buf.String(), "载入失败") {
				t.Fatalf("必须记录 Error 日志，实际日志=%q", buf.String())
			}
		})
	}
}

// ---------- ac-P2 / aw-P1：列表敏感值还原的 YAML 引号往返 ----------

// parseRecipientURLs 用项目同款 YAML 库解析还原后的配置，
// 断言它仍是合法 YAML 且值没有被改写。
func parseRecipientURLs(t *testing.T, content string) []string {
	t.Helper()
	var cfg struct {
		RecipientURL []string `yaml:"recipient-url"`
	}
	if err := yaml.Unmarshal([]byte(content), &cfg); err != nil {
		t.Fatalf("还原后的配置不是合法 YAML: %v\n内容:\n%s", err, content)
	}
	return cfg.RecipientURL
}

// 脱敏 → 原样提交 → 还原之后，每一项的值必须与磁盘原文一致。
// 修复前：单引号不转义（内嵌 ' 产出非法 YAML），双引号不反转义（反斜杠被当成字面量）。
func TestRestoreListSecretsYAMLRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name   string
		onDisk string
		want   []string
	}{
		{
			name:   "裸标量含单引号",
			onDisk: "recipient-url:\n  - it's\n",
			want:   []string{"it's"},
		},
		{
			name:   "双引号含转义引号",
			onDisk: "recipient-url:\n  - \"a\\\"b\"\n",
			want:   []string{`a"b`},
		},
		{
			name:   "单引号已双写",
			onDisk: "recipient-url:\n  - 'a''b'\n",
			want:   []string{"a'b"},
		},
		{
			name:   "双引号含换行",
			onDisk: "recipient-url:\n  - \"a\\nb\"\n",
			want:   []string{"a\nb"},
		},
		{
			name:   "带引号的 null 仍是字符串",
			onDisk: "recipient-url:\n  - \"null\"\n",
			want:   []string{"null"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := mustRestore(t, redactConfigSecrets(tc.onDisk), tc.onDisk)
			values := parseRecipientURLs(t, got)
			if len(values) != len(tc.want) {
				t.Fatalf("条目数变了: got=%q want=%q\n内容:\n%s", values, tc.want, got)
			}
			for i := range tc.want {
				if values[i] != tc.want[i] {
					t.Fatalf("第 %d 项被改写: got=%q want=%q\n内容:\n%s", i, values[i], tc.want[i], got)
				}
			}
		})
	}
}

// 用户把占位符改成含单引号的新值时，写回同样必须转义，
// 否则整份配置的 YAML 预检失败（保存恒 400）。
func TestRestoreListSecretsEscapesUserValue(t *testing.T) {
	onDisk := "recipient-url:\n  - 'old'\n"
	submitted := "recipient-url:\n  - it's new\n"
	got := mustRestore(t, submitted, onDisk)
	values := parseRecipientURLs(t, got)
	if len(values) != 1 || values[0] != "it's new" {
		t.Fatalf("用户新值被改写: %q\n内容:\n%s", values, got)
	}
}

// 行尾必须保留：CRLF 配置里的列表项不能被重建成裸 LF。
func TestRestoreListSecretsPreservesCRLF(t *testing.T) {
	onDisk := "recipient-url:\r\n  - 'ntfy://a'\r\n  - 'ntfy://b'\r\n"
	got := mustRestore(t, redactConfigSecrets(onDisk), onDisk)
	if got != onDisk {
		t.Fatalf("CRLF 往返不是恒等变换:\n原文: %q\n往返: %q", onDisk, got)
	}
}

// ---------- ac-P3：YAML 空值字面量 null / ~ ----------

// 未加引号的 null/~ 在 YAML 里就是空值，必须按空处理；
// 带引号的 "null" 是合法字符串，必须原样保留。
func TestNullYAMLLiteralsAreTreatedAsEmpty(t *testing.T) {
	t.Run("api-key null 必须写回", func(t *testing.T) {
		got, changed := ensureAPIKeyPersisted("api-key: null\n", "GENKEY")
		if !changed || !strings.Contains(got, `api-key: "GENKEY"`) {
			t.Fatalf("api-key: null 应视为空并写回生成值，changed=%v 内容=%q", changed, got)
		}
	})
	t.Run("api-key 带引号的 null 是合法字符串", func(t *testing.T) {
		in := "api-key: \"null\"\n"
		got, changed := ensureAPIKeyPersisted(in, "GENKEY")
		if changed || got != in {
			t.Fatalf("带引号的 \"null\" 不得覆盖，changed=%v 内容=%q", changed, got)
		}
	})
	t.Run("subscription-key ~ 必须写回", func(t *testing.T) {
		got, changed := ensureSubscriptionKeyPersisted("api-key: 'admin'\nsubscription-key: ~\n", "GENSUB")
		if !changed || !strings.Contains(got, `subscription-key: "GENSUB"`) {
			t.Fatalf("subscription-key: ~ 应视为空并写回，changed=%v 内容=%q", changed, got)
		}
	})
	for _, tc := range []struct{ name, in string }{
		{"speed-test-url null", "speed-test-url: null\n"},
		{"speed-test-url ~", "speed-test-url: ~\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := ensureSpeedTestURL(tc.in)
			if !changed || !strings.Contains(got, `speed-test-url: "random"`) {
				t.Fatalf("空值字面量应补 random，changed=%v 内容=%q", changed, got)
			}
		})
	}
	t.Run("speed-test-url 显式空引号是用户意图", func(t *testing.T) {
		in := "speed-test-url: ''\n"
		got, changed := ensureSpeedTestURL(in)
		if changed || got != in {
			t.Fatalf("显式 '' 表示关闭测速，不得覆盖，changed=%v 内容=%q", changed, got)
		}
	})
	t.Run("speed-test-url 带引号的 null 是具体地址", func(t *testing.T) {
		in := "speed-test-url: \"null\"\n"
		got, changed := ensureSpeedTestURL(in)
		if changed || got != in {
			t.Fatalf("带引号的 \"null\" 是合法标量，不得覆盖，changed=%v 内容=%q", changed, got)
		}
	})
}

// ---------- aw-S3：readDirFiles 静默吞错 ----------

// 目录读不出来时必须留下日志线索，而不是与「空目录」完全同形。
func TestReadDirFilesLogsError(t *testing.T) {
	buf := captureSlog(t)
	got := readDirFiles(filepath.Join(t.TempDir(), "missing"))
	if len(got) != 0 {
		t.Fatalf("不存在的目录应返回空列表，实际 %v", got)
	}
	if !strings.Contains(buf.String(), "读取目录失败") {
		t.Fatalf("os.ReadDir 失败必须记录 Warn 日志，实际日志=%q", buf.String())
	}
}
