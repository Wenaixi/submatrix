package producer_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
	"github.com/Wenaixi/submatrix/converter/producer"
)

// captureSlog 把默认 logger 临时换成写入缓冲区的文本处理器，测试结束还原。
func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// qxTrojanNode 构造一个必定产出 QX 行的 trojan+tls 节点，extra 覆盖默认字段。
func qxTrojanNode(extra map[string]any) model.Proxy {
	m := map[string]any{
		"name": "QX", "type": "trojan", "server": "1.2.3.4", "port": 443,
		"password": "pw", "tls": true,
	}
	for k, v := range extra {
		m[k] = v
	}
	return model.Normalize(m)
}

func produceQXLine(t *testing.T, p model.Proxy) string {
	t.Helper()
	out, err := producer.Produce([]model.Proxy{p}, "qx", producer.Options{})
	if err != nil {
		t.Fatalf("Produce 失败: %v", err)
	}
	return string(out)
}

// TestQXTLSVerificationRejectsNonBool 固化 SC-3：
// mihomo 的 name-cert-verify 语义是证书 DNSName 字符串，而 QX 的 tls-verification
// 是布尔。非布尔值即使不含换行也是非法配置，必须丢弃并告警，不能照写。
func TestQXTLSVerificationRejectsNonBool(t *testing.T) {
	logs := captureSlog(t)
	body := produceQXLine(t, qxTrojanNode(map[string]any{"name-cert-verify": "example.com"}))

	if strings.Contains(body, "tls-verification") {
		t.Errorf("非布尔的 name-cert-verify 不应输出 tls-verification：%s", body)
	}
	if !strings.Contains(logs.String(), "tls-verification") {
		t.Errorf("丢弃非布尔值时应告警，日志：%q", logs.String())
	}

	// 对照：布尔值仍按原语义输出（name 优先，skip 取反）。
	if got := produceQXLine(t, qxTrojanNode(map[string]any{"name-cert-verify": false, "skip-cert-verify": true})); !strings.Contains(got, "tls-verification=false") {
		t.Errorf("布尔 name-cert-verify 应优先输出 tls-verification=false：%s", got)
	}
	if got := produceQXLine(t, qxTrojanNode(map[string]any{"skip-cert-verify": true})); !strings.Contains(got, "tls-verification=false") {
		t.Errorf("skip-cert-verify=true 应输出 tls-verification=false：%s", got)
	}
}

// TestQXValuesCannotForgeLines 固化 SC-3 的注入面：
// tfo / udp / name-cert-verify 的值来自外部订阅源，含换行时不得折断成伪造代理行。
func TestQXValuesCannotForgeLines(t *testing.T) {
	const evil = "true\nss://pwned@evil:1#x"
	cases := []struct {
		name  string
		extra map[string]any
	}{
		{"fast-open", map[string]any{"tfo": evil}},
		{"udp-relay", map[string]any{"udp": evil}},
		{"tls-verification", map[string]any{"name-cert-verify": evil}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := produceQXLine(t, qxTrojanNode(c.extra))
			for _, line := range strings.Split(body, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "ss://pwned") {
					t.Errorf("%s 的换行注入了伪造代理行：%q", c.name, line)
				}
			}
		})
	}
}
