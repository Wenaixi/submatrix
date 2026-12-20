package main

import (
	"reflect"
	"strings"
	"testing"
)

// CU-1 回归：recipient-url 与 local-content 同属凭据
// （app/config_redact_list.go 已把 recipient-url 定性为凭据：URL 里的
// tgram bot token、bark 设备密钥、ss:// 的用户名都能直接冒用）。
// 三处断面必须同时守住：带数字下标的路径、整列表容器、组内 local-content 文本。
func TestSensitiveCredentialListPaths(t *testing.T) {
	for _, p := range []string{
		"recipient-url",
		"recipient-url.0",
		"groups.0.local-content",
	} {
		if !isSensitiveKeyPath(p) {
			t.Errorf("应为敏感键路径: %s", p)
		}
	}
	for _, p := range []string{"listen-port", "groups.0.name", "groups.0.urls.0"} {
		if isSensitiveKeyPath(p) {
			t.Errorf("不应为敏感键路径: %s", p)
		}
	}
}

// TestMaskSensitiveValueCredentialLists 锁住 get 的三条输出路径：
// recipient-url.0（标量）、recipient-url（整列表容器）、groups.0.local-content。
func TestMaskSensitiveValueCredentialLists(t *testing.T) {
	const tg = "tgram://123456789:AAH-bot-token-secret/-1002149239223"
	const bark = "bark://bark-device-key-123456789@api.day.app"
	const local = "ss://YWVzLTI1Ni1nY206cGFzc3dvcmQ=@1.2.3.4:8388#node"

	// 整列表：容器分支必须逐叶子掩码，不能只看路径是否 URL 字段。
	out := maskSensitiveValue(reflect.ValueOf([]string{tg, bark}), "recipient-url")
	raw, err := yamlMarshal(out)
	if err != nil {
		t.Fatalf("序列化脱敏结果失败: %v", err)
	}
	for _, secret := range []string{"AAH-bot-token-secret", "bark-device-key-123456789"} {
		if strings.Contains(raw, secret) {
			t.Errorf("列表项凭据必须掩码，%q 仍在输出里: %s", secret, raw)
		}
	}

	// 带下标的标量路径：末段是数字下标，判定要跳过它看 recipient-url。
	got := maskSensitiveValue(reflect.ValueOf(tg), "recipient-url.0")
	if s, ok := got.(string); !ok || strings.Contains(s, "AAH-bot-token-secret") {
		t.Errorf("recipient-url.0 必须掩码，得到 %v", got)
	}

	// 组内 local-content：节点 URI 原文含凭据。
	gotLocal := maskSensitiveValue(reflect.ValueOf(local), "groups.0.local-content")
	if s, ok := gotLocal.(string); !ok || strings.Contains(s, "YWVzLTI1Ni1nY206cGFzc3dvcmQ=") {
		t.Errorf("local-content 必须掩码，得到 %v", gotLocal)
	}

	// 阳性对照：api-key 既有掩码行为不得回退。
	if got := maskSensitiveValue(reflect.ValueOf("supersecretvalue1234"), "api-key"); got == "supersecretvalue1234" {
		t.Error("api-key 标量掩码回退")
	}
}
