package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// cmd-assets-m7 回归：recipient-url.0 这类「敏感键 + 数字下标」路径会走整段
// 分支，默认脱敏只按 URL 字段剥 query，tgram bot token 与 bark 设备密钥都
// 原样输出。必须经过 getCmd 真实命令断言，不能只测 helper。
func TestGetSensitiveIndexedPathMasked(t *testing.T) {
	const tg = "tgram://123456789:AAH-bot-token-secret/-1002149239223"
	const bark = "bark://bark-device-key-123456789@api.day.app"
	p := writeTempConfig(t,
		"listen-port: ':8199'\n"+
			"api-key: 'k1234567890'\n"+
			"recipient-url:\n"+
			"  - '"+tg+"'\n"+
			"  - '"+bark+"'\n")

	for i, secret := range []string{"AAH-bot-token-secret", "bark-device-key-123456789"} {
		path := "recipient-url." + strconv.Itoa(i)
		out := captureStdout(t, func() {
			if got := runCLI([]string{"subctl", "--config", p, "get", path}); got != 0 {
				t.Errorf("get %s 应成功，退出码 %d", path, got)
			}
		})
		if strings.Contains(out, secret) {
			t.Errorf("get %s 默认输出泄漏凭据 %q: %q", path, secret, out)
		}
	}

	// --raw 明文语义不变：显式要求原文时仍可读。
	out := captureStdout(t, func() {
		if got := runCLI([]string{"subctl", "--config", p, "get", "--raw", "recipient-url.0"}); got != 0 {
			t.Errorf("get --raw recipient-url.0 应成功，退出码 %d", got)
		}
	})
	if !strings.Contains(out, "AAH-bot-token-secret") {
		t.Errorf("--raw 应保持明文，得到 %q", out)
	}
}

// cmd-assets-m8 回归：saveConfig 把 nil FilterProtocols 物化成 []，
// 重载后非 nil 空切片取代默认 [http]，http 明文节点被静默放行检测。
// 三态必须保住：nil 不落键、显式空仍为空、自定义原样。
func TestSaveConfigPreservesFilterProtocolsTriState(t *testing.T) {
	orig := "listen-port: ':8199'\n" +
		"api-key: 'k1234567890'\n" +
		"groups:\n" +
		"  - name: nilg\n" +
		"    urls: [https://a.example/x.yaml]\n" +
		"  - name: emptyg\n" +
		"    urls: [https://a.example/x.yaml]\n" +
		"    filter-protocols: []\n" +
		"  - name: cust\n" +
		"    urls: [https://a.example/x.yaml]\n" +
		"    filter-protocols: [vless, http]\n"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatalf("写原配置失败: %v", err)
	}
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatalf("加载原配置失败: %v", err)
	}
	if len(cfg.Groups) != 3 || cfg.Groups[0].FilterProtocols != nil {
		t.Fatalf("前置不符: groups=%d first=%#v", len(cfg.Groups), cfg.Groups[0].FilterProtocols)
	}
	cfg.ListenPort = ":18201"
	if err := saveConfig(path, cfg); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读回文件失败: %v", err)
	}
	if n := strings.Count(string(raw), "filter-protocols:"); n != 2 {
		t.Errorf("应只有显式空/自定义两处 filter-protocols 键，实际 %d 处:\n%s", n, raw)
	}
	got, err := loadConfig(path)
	if err != nil {
		t.Fatalf("重载失败: %v", err)
	}
	if got.Groups[0].FilterProtocols != nil {
		t.Errorf("未配组重载后应为 nil，实际 %#v", got.Groups[0].FilterProtocols)
	}
	if fp := config.ResolveGroup(got.Groups[0], *got).FilterProtocols; len(fp) != 1 || fp[0] != "http" {
		t.Errorf("未配组应解析为默认 [http]，实际 %#v", fp)
	}
	if got.Groups[1].FilterProtocols == nil || len(got.Groups[1].FilterProtocols) != 0 {
		t.Errorf("显式空组重载后应为非 nil 空切片，实际 %#v", got.Groups[1].FilterProtocols)
	}
	if fp := config.ResolveGroup(got.Groups[1], *got).FilterProtocols; len(fp) != 0 {
		t.Errorf("显式空组解析后应仍为空（不过滤），实际 %#v", fp)
	}
	if fp := got.Groups[2].FilterProtocols; len(fp) != 2 || fp[0] != "vless" || fp[1] != "http" {
		t.Errorf("自定义组往返不符: %#v", fp)
	}
}
