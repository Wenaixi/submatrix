package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLog 写一份测试日志并返回路径。
func writeLog(tb testing.TB, content string) string {
	tb.Helper()
	p := filepath.Join(tb.TempDir(), "subs-check-pro.log")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		tb.Fatalf("准备日志失败: %v", err)
	}
	return p
}

// TestReadLastNLinesTail 锁定倒读主路径：只取末尾 n 行且保持原始顺序。
func TestReadLastNLinesTail(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 1000; i++ {
		fmt.Fprintf(&b, "line-%04d\n", i)
	}
	got, err := ReadLastNLines(writeLog(t, b.String()), 100)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(got) != 100 {
		t.Fatalf("应返回 100 行，实际 %d", len(got))
	}
	if got[0] != "line-0901" || got[99] != "line-1000" {
		t.Fatalf("首尾行不符: %q ... %q", got[0], got[99])
	}
}

// TestReadLastNLinesEdgeCases 覆盖末行无换行、行数不足 n、空文件、空行与 CRLF。
// 每一项都必须与旧的全量顺序读口径一致。
func TestReadLastNLinesEdgeCases(t *testing.T) {
	cases := []struct {
		name    string
		content string
		n       int
		want    []string
	}{
		{"末行无换行", "a\nb\nc", 2, []string{"b", "c"}},
		{"行数不足", "a\nb\n", 10, []string{"a", "b"}},
		{"空文件", "", 10, []string{}},
		{"空行也计数", "a\n\n\nb\n", 3, []string{"", "", "b"}},
		{"CRLF 保留回车", "x\r\ny\r\n", 2, []string{"x\r", "y\r"}},
		{"n 为 1", "a\nb\nc\n", 1, []string{"c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadLastNLines(writeLog(t, tc.content), tc.n)
			if err != nil {
				t.Fatalf("读取失败: %v", err)
			}
			if len(got) != len(tc.want) || strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

// benchLogPath 造一份接近 lumberjack 单文件上限的日志（10MB，每行约 200 字节）。
func benchLogPath(b *testing.B) string {
	b.Helper()
	line := strings.Repeat("x", 180) + " INFO 检测节点完成\n"
	var sb strings.Builder
	for sb.Len() < 10*1024*1024 {
		sb.WriteString(line)
	}
	return writeLog(b, sb.String())
}

// BenchmarkReadLastNLines 是倒读主路径。
// 与 BenchmarkReadLastNLinesSequential（旧的全量顺序读）跑同一份 10MB 日志，
// 用 `go test ./app/ -run '^$' -bench ReadLastNLines` 对比。
func BenchmarkReadLastNLines(b *testing.B) {
	p := benchLogPath(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ReadLastNLines(p, MaxLogLines); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkReadLastNLinesSequential 是改造前的实现（保留为回退路径），作对比基线。
func BenchmarkReadLastNLinesSequential(b *testing.B) {
	p := benchLogPath(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := readAllLinesRing(p, MaxLogLines); err != nil {
			b.Fatal(err)
		}
	}
}
