package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// oversizedLine 比 64KB 读块大出约 6KB，保证倒读的第一块必然落在行中间。
var oversizedLine = strings.Repeat("x", 70*1024)

// writeTailLog 写一份临时日志并返回路径。
func writeTailLog(tb testing.TB, content string) string {
	tb.Helper()
	p := filepath.Join(tb.TempDir(), "subs-check-pro.log")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		tb.Fatalf("准备日志失败: %v", err)
	}
	return p
}

// TestReadLastNLinesOversizedResults 锁定超长行回退后的最终结果。
// want 全部按旧的全量顺序读口径手算：超长行整行跳过，其余行照常进环形缓冲；
// 每个用例同时与 readAllLinesRing（旧实现）逐行比对。
func TestReadLastNLinesOversizedResults(t *testing.T) {
	// 1 万条短行约 110KB，迫使倒读跨多个 64KB 块后才能凑够 100 行。
	var manyLines strings.Builder
	for i := 1; i <= 10000; i++ {
		fmt.Fprintf(&manyLines, "line-%05d\n", i)
	}
	wantTail := make([]string, 0, 100)
	for i := 9901; i <= 10000; i++ {
		wantTail = append(wantTail, fmt.Sprintf("line-%05d", i))
	}
	exactMax := strings.Repeat("y", maxLogLineSize)

	cases := []struct {
		name    string
		content string
		n       int
		want    []string
	}{
		{"单个超长行", oversizedLine + "\n", 1, []string{}},
		{"超长行夹在短行之间 n=2", "head\n" + oversizedLine + "\ntail-1\ntail-2\n", 2, []string{"tail-1", "tail-2"}},
		{"超长行夹在短行之间 n=3", "head\n" + oversizedLine + "\ntail-1\ntail-2\n", 3, []string{"head", "tail-1", "tail-2"}},
		{"超长行在末尾无换行 n=2", "before-1\nbefore-2\n" + oversizedLine, 2, []string{"before-1", "before-2"}},
		{"超长行在末尾无换行 n=1", "before-1\nbefore-2\n" + oversizedLine, 1, []string{"before-2"}},
		{"只有超长行且无换行", oversizedLine, 1, []string{}},
		{"超长行超过 maxTail", "head\n" + strings.Repeat("z", 300*1024) + "\n", 1, []string{"head"}},
		{"恰好 64KB-1 含换行仍保留", exactMax[:maxLogLineSize-1] + "\n", 1, []string{exactMax[:maxLogLineSize-1]}},
		{"恰好 64KB 含换行按旧口径跳过", exactMax + "\n", 1, []string{}},
		{"超长行不在末尾 n 行内", "head\n" + oversizedLine + "\ntail\n", 1, []string{"tail"}},
		{"正常短行不受影响", manyLines.String(), 100, wantTail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeTailLog(t, tc.content)
			got, err := ReadLastNLines(p, tc.n)
			if err != nil {
				t.Fatalf("读取失败: %v", err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
			old, err := readAllLinesRing(p, tc.n)
			if err != nil {
				t.Fatalf("顺序读失败: %v", err)
			}
			if !slices.Equal(got, old) {
				t.Fatalf("与旧口径不一致: old %q, new %q", old, got)
			}
		})
	}
}

// TestReadLastNLinesOversizedFallsBack 直接锁定倒读的放弃分支：
// wantOK=false 的用例必须由 readLastNLinesFromEnd 主动返回 ok=false，
// 否则说明超长行被当成完整行返回（或根本没走到判定）。
func TestReadLastNLinesOversizedFallsBack(t *testing.T) {
	cases := []struct {
		name    string
		content string
		n       int
		wantOK  bool
	}{
		{"单个超长行", oversizedLine + "\n", 1, false},
		{"超长行在末尾无换行", "short\n" + oversizedLine, 1, false},
		{"超长行超过 maxTail", "head\n" + strings.Repeat("z", 300*1024) + "\n", 1, false},
		{"恰好 64KB 含换行", strings.Repeat("y", maxLogLineSize) + "\n", 1, false},
		{"正常短行", "a\nb\nc\n", 2, true},
		{"超长行不在末尾 n 行内", "head\n" + oversizedLine + "\ntail\n", 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, err := readLastNLinesFromEnd(writeTailLog(t, tc.content), tc.n)
			if err != nil {
				t.Fatalf("倒读失败: %v", err)
			}
			if ok != tc.wantOK {
				t.Fatalf("倒读 ok=%v, want %v（wantOK=false 表示必须回退顺序读）", ok, tc.wantOK)
			}
		})
	}
}

// TestTailCompleteLinesOversized 是 tailCompleteLines 的单元边界：
// 顺序路径按「含换行的整行 > 64KB」跳过，这里少一个换行字节，故必须用 >=
// 保守回退，边界情形一律交给顺序读。
func TestTailCompleteLinesOversized(t *testing.T) {
	maxLine := strings.Repeat("y", maxLogLineSize)
	maxMinusOne := strings.Repeat("y", maxLogLineSize-1)

	cases := []struct {
		name    string
		data    string
		n       int
		atStart bool
		want    []string
		wantOK  bool
	}{
		{"短行正常返回", "a\nb\n", 2, true, []string{"a", "b"}, true},
		{"超长行在末尾", maxLine + "\n", 1, true, nil, false},
		{"恰好 64KB 也回退", maxLine, 1, true, nil, false},
		{"64KB-1 不回退", maxMinusOne, 1, true, []string{maxMinusOne}, true},
		{"超长行不在末尾 n 行内", maxLine + "\ntail\n", 1, true, []string{"tail"}, true},
		{"未到文件头且恰好 n 段", "frag", 1, false, nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tailCompleteLines([]byte(tc.data), tc.n, tc.atStart)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v, want %v", ok, tc.wantOK)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}
