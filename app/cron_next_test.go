package app

import (
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

// TestNextCronTimeFiveFields 覆盖标准 5 字段表达式。
func TestNextCronTimeFiveFields(t *testing.T) {
	base := time.Date(2026, 11, 21, 18, 30, 0, 0, time.Local)

	cases := []struct {
		name string
		expr string
		want time.Time
	}{
		{
			// 每天 2 点：今天是 18:30，下一次是明天 02:00
			name: "每天凌晨两点",
			expr: "0 2 * * *",
			want: time.Date(2026, 11, 22, 2, 0, 0, 0, time.Local),
		},
		{
			// 今天是周六(2026-11-21)，每周一 4 点 → 2026-11-23
			name: "每周一凌晨四点",
			expr: "0 4 * * 1",
			want: time.Date(2026, 11, 23, 4, 0, 0, 0, time.Local),
		},
		{
			// 每月 1 日 0 点：下一次 12-01
			name: "每月一号零点",
			expr: "0 0 1 * *",
			want: time.Date(2026, 12, 1, 0, 0, 0, 0, time.Local),
		},
		{
			// 每 30 分钟：18:30 之后是 19:00
			name: "每三十分钟",
			expr: "*/30 * * * *",
			want: time.Date(2026, 11, 21, 19, 0, 0, 0, time.Local),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := nextCronTime(tc.expr, base)
			if !ok {
				t.Fatalf("表达式 %q 应能求解下一次时间", tc.expr)
			}
			if !got.Equal(tc.want) {
				t.Errorf("表达式 %q: got %s, want %s", tc.expr, got, tc.want)
			}
		})
	}
}

// TestNextCronTimeSixFields 覆盖带秒的 6 字段表达式：秒字段必须精确参与匹配。
func TestNextCronTimeSixFields(t *testing.T) {
	base := time.Date(2026, 11, 21, 18, 30, 0, 0, time.Local)

	cases := []struct {
		name string
		expr string
		want time.Time
	}{
		{
			// 每天 02:00:30
			name: "六字段指定秒",
			expr: "30 0 2 * * *",
			want: time.Date(2026, 11, 22, 2, 0, 30, 0, time.Local),
		},
		{
			// 当前 18:30:00，每 15 秒一次 → 18:30:15
			name: "六字段高频秒",
			expr: "*/15 * * * * *",
			want: time.Date(2026, 11, 21, 18, 30, 15, 0, time.Local),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := nextCronTime(tc.expr, base)
			if !ok {
				t.Fatalf("表达式 %q 应能求解下一次时间", tc.expr)
			}
			if !got.Equal(tc.want) {
				t.Errorf("表达式 %q: got %s, want %s", tc.expr, got, tc.want)
			}
		})
	}
}

// TestNextCronTimeRejectsBadFieldCount 字段数不对时必须返回 false，让上层退回间隔模式。
func TestNextCronTimeRejectsBadFieldCount(t *testing.T) {
	base := time.Now()
	for _, expr := range []string{"", "0 2", "0 0 2 * * * *", "not a cron"} {
		if _, ok := nextCronTime(expr, base); ok {
			t.Errorf("非法表达式 %q 不应求解成功", expr)
		}
	}
}

// TestNextRunTimeUsesCurrentMoment cron 模式下下次运行时间必须按当前时刻重算，
// 不能沿用已经过去的计划时刻（检测跑久了会把"过去"报成"下次"）。
func TestNextRunTimeUsesCurrentMoment(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	config.GlobalConfig = &config.Config{CronExpression: "0 2 * * *"}
	app := &App{interval: 2880}

	// 取一个"检测刚在 13:00 结束"的时刻：下一次必须是次日 02:00，而不是当天的 02:00
	from := time.Date(2026, 11, 21, 13, 0, 0, 0, time.Local)
	got := app.nextRunTime(from)
	want := time.Date(2026, 11, 22, 2, 0, 0, 0, time.Local)
	if !got.Equal(want) {
		t.Errorf("cron 模式下次运行 = %s, want %s", got, want)
	}
	if !got.After(from) {
		t.Errorf("下次运行时间必须晚于当前时刻 %s, 实际 %s", from, got)
	}
}

// TestNextRunTimeFallsBackToInterval cron 为空时按检测间隔计算。
func TestNextRunTimeFallsBackToInterval(t *testing.T) {
	old := config.GlobalConfig
	defer func() { config.GlobalConfig = old }()

	config.GlobalConfig = &config.Config{CronExpression: ""}
	app := &App{interval: 60}

	from := time.Date(2026, 11, 21, 13, 0, 0, 0, time.Local)
	got := app.nextRunTime(from)
	want := from.Add(60 * time.Minute)
	if !got.Equal(want) {
		t.Errorf("间隔模式下次运行 = %s, want %s", got, want)
	}
}
