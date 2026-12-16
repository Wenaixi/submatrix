package proxies

import (
	"context"
	"strings"
	"testing"
)

// 本组测试守护「Local ISP 假国家码」缺陷的修复。
//
// 缺陷回顾：上游 checkip 对 CN 节点硬编码返回 countryCodeTag = "Local ISP"
//（见 checkip@v0.5.6/pkg/ipinfo/analyze.go:34）。它是「本地 ISP」这句人话，
// 既不是国家码也不是国家名。原样传到 Rename 会因不匹配两位字母正则而
// 退化成海盗旗，节点名变成 🏴‍☠Local ISP_1。

// TestFixLocalISPCountryTag 覆盖假国家码被替换成真实国家码的各种形态。
func TestFixLocalISPCountryTag(t *testing.T) {
	cases := []struct {
		desc string
		tag  string
		loc  string
		want string
	}{
		{
			desc: "CN 节点的 Local ISP 换成 CN 国家码",
			tag:  "Local ISP",
			loc:  "CN",
			want: "CN",
		},
		{
			desc: "小写 loc 归一化为大写",
			tag:  "Local ISP",
			loc:  "cn",
			want: "CN",
		},
		{
			desc: "大小写不同的假标签也要识别",
			tag:  "local isp",
			loc:  "CN",
			want: "CN",
		},
		{
			desc: "拿不到真实国家码时留空而不是保留假标签",
			tag:  "Local ISP",
			loc:  "",
			want: "",
		},
		{
			desc: "loc 不是国家码时同样留空",
			tag:  "Local ISP",
			loc:  "Local ISP",
			want: "",
		},
		{
			desc: "带角标的国家码仍可取前两位",
			tag:  "Local ISP",
			loc:  "CN²",
			want: "CN",
		},
		{
			desc: "正常角标原样返回（不受修复影响）",
			tag:  "HK¹",
			loc:  "HK",
			want: "HK¹",
		},
		{
			desc: "空角标原样返回",
			tag:  "",
			loc:  "JP",
			want: "",
		},
	}
	for _, c := range cases {
		if got := fixLocalISPCountryTag(c.tag, c.loc); got != c.want {
			t.Errorf("%s: fixLocalISPCountryTag(%q,%q) = %q，期望 %q",
				c.desc, c.tag, c.loc, got, c.want)
		}
	}
}

// TestLocalISPNotInNodeName 是缺陷的端到端回归：确保
// 🏴‍☠Local ISP_1 这种名字不再可能出现，而是带正确国旗的 CN 节点名。
func TestLocalISPNotInNodeName(t *testing.T) {
	ResetRenameCounter()

	tag := fixLocalISPCountryTag("Local ISP", "CN")
	got := Rename("CN", tag, true)

	if strings.Contains(got, "Local ISP") {
		t.Fatalf("节点名仍包含 Local ISP：%q", got)
	}
	if !strings.HasPrefix(got, "🇨🇳") {
		t.Fatalf("CN 节点应带中国国旗，得到 %q", got)
	}
	if got != "🇨🇳CN_1" {
		t.Fatalf("节点名 = %q，期望 🇨🇳CN_1", got)
	}
}

// TestFinalizeAnalysisFixesLocalISPAndMode 守护统一收尾：
// 无论走哪条返回路径，假国家码都会被修掉；off 模式不产出 ISP 标签。
func TestFinalizeAnalysisFixesLocalISPAndMode(t *testing.T) {
	// off 模式：不查 ISP，标签必须为空，但国家码仍被修复。
	loc, ip, code, tag, err := finalizeAnalysis(context.Background(), nil, ISPModeOff, "CN", "1.2.3.4", "Local ISP", "[原生|机房]")
	if err != nil {
		t.Fatalf("不应返回错误: %v", err)
	}
	if code != "CN" {
		t.Errorf("国家角标应修复为 CN，得到 %q", code)
	}
	if tag != "" {
		t.Errorf("off 模式不应产出 ISP 标签，得到 %q", tag)
	}
	if loc != "CN" || ip != "1.2.3.4" {
		t.Errorf("loc/ip 应原样透传，得到 %q/%q", loc, ip)
	}

	// 空 IP 的 auto 模式：无源可查，退回上游结果（若上游有值）。
	_, _, code2, tag2, _ := finalizeAnalysis(context.Background(), nil, ISPModeAuto, "", "", "Local ISP", "[原生|机房]")
	if code2 != "" {
		t.Errorf("无 loc 时假角标应留空，得到 %q", code2)
	}
	_ = tag2
}

// 防止竞态：频繁开关模式解析不应 panic。
func TestISPModeOf(t *testing.T) {
	cases := []struct {
		enabled bool
		mode    string
		want    string
	}{
		{false, ISPModeAuto, ISPModeOff},
		{false, ISPModeLocal, ISPModeOff},
		{true, "", ISPModeAuto},
		{true, "auto", ISPModeAuto},
		{true, "local", ISPModeLocal},
		{true, "off", ISPModeOff},
		{true, "LOCAL", ISPModeLocal},
		{true, "  local  ", ISPModeLocal},
		{true, "bogus", ISPModeAuto},
	}
	for _, c := range cases {
		if got := ISPModeOf(c.enabled, c.mode); got != c.want {
			t.Errorf("ISPModeOf(%v,%q) = %q，期望 %q", c.enabled, c.mode, got, c.want)
		}
	}
}

// 守护 httpClient 为 nil 时 online 查询不 panic。
func TestQueryISPOnlineNilClient(t *testing.T) {
	if got := queryISPOnline(context.Background(), nil, "1.2.3.4"); got != "" {
		t.Errorf("nil client 应返回空串，得到 %q", got)
	}
}
