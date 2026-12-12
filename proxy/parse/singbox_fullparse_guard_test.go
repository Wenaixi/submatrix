package parse

// 本文件锁定 Sing-Box 整份解析的前置守卫（proxy-config-03）。
//
// ParseSingBoxWithMetadata 是 parse.go / stream.go 里第一个被调用的解析器，
// 唯一门槛曾是「正文含 outbounds 子串」：命中后先整份复制进 cleanBuf，
// 再对整份文档 yaml.Unmarshal（goccy 峰值约为原文 100~150 倍）。
// 放大因此发生在分块防护之前，等于防护不存在。

import (
	"strings"
	"testing"
)

const singboxVmessJSON = `{"outbounds":[{"type":"vmess","tag":"n1","server":"1.2.3.4","server_port":443,"uuid":"11111111-2222-3333-4444-555555555555"}]}`

func TestParseSingBoxAcceptsJSONAndYAML(t *testing.T) {
	if got := ParseSingBoxWithMetadata([]byte(singboxVmessJSON)); len(got) != 1 {
		t.Fatalf("JSON 形态应解析出 1 个节点，实际 %d", len(got))
	}
	// YAML 形态（首个有效字符不是 '{'）必须照旧支持：这是「只认 '{'」判据会误伤的场景。
	yamlForm := "outbounds:\n  - type: vmess\n    tag: n1\n    server: 1.2.3.4\n    server_port: 443\n    uuid: 11111111-2222-3333-4444-555555555555\n"
	if got := ParseSingBoxWithMetadata([]byte(yamlForm)); len(got) != 1 {
		t.Fatalf("YAML 形态应解析出 1 个节点，实际 %d", len(got))
	}
}

func TestParseSingBoxRejectsOversizePayload(t *testing.T) {
	// 超限正文必须在建 AST 之前放弃，交给分块/行级路径；
	// 该体积远超任何真实 sing-box 配置。
	pad := strings.Repeat("x", 10<<20)
	data := `{"outbounds":[{"type":"vmess","server":"1.2.3.4","server_port":443,"uuid":"u"}],"pad":"` + pad + `"}`
	if got := ParseSingBoxWithMetadata([]byte(data)); len(got) != 0 {
		t.Fatalf("超限正文不应整份解析，实际解析出 %d 个节点", len(got))
	}
}
