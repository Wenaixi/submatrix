package parser_test

import (
	"encoding/base64"
	"net/url"
	"testing"

	"github.com/Wenaixi/submatrix/converter/parser"
)

// 本文件的用例取自官方 backend/src/test/proxy-parsers/uri.spec.js，
// 用来验证 Go 实现与官方口径的行为一致。

// 官方用例：SIP002 Base64URL 形态的 userinfo（URL 安全字母表）
func TestOfficialSIP002Base64URL(t *testing.T) {
	// Base64.encodeURI('aes-128-gcm:aa>')
	userinfo := encodeURIBase64("aes-128-gcm:aa>")
	ps, err := parser.Parse("ss://" + userinfo + "@ss.example.com:8388#SS%20Base64URL")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	p := ps[0]
	if p.Name() != "SS Base64URL" {
		t.Fatalf("name = %q", p.Name())
	}
	if p.Server() != "ss.example.com" || p.Port() != 8388 {
		t.Fatalf("server:port = %s:%d", p.Server(), p.Port())
	}
	if p.GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher = %q", p.GetString("cipher"))
	}
	if p.GetString("password") != "aa>" {
		t.Fatalf("password = %q", p.GetString("password"))
	}
}

// 官方用例：明文 userinfo，密码含特殊字符且经 URL 编码
func TestOfficialSIP002PlainWithSpecialPassword(t *testing.T) {
	password := "sec:ret@/plus+"
	encoded := url.PathEscape("aes-128-gcm:" + password)
	// PathEscape 不会转义 +，但官方样本用的是 encodeURIComponent，等价于 QueryEscape
	encoded = url.QueryEscape("aes-128-gcm:" + password)
	ps, err := parser.Parse("ss://" + encoded + "@ss.example.com:8388#SS%20Plain")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	p := ps[0]
	if p.GetString("cipher") != "aes-128-gcm" {
		t.Fatalf("cipher = %q", p.GetString("cipher"))
	}
	if p.GetString("password") != password {
		t.Fatalf("password = %q, want %q", p.GetString("password"), password)
	}
}

// 官方用例：udp=0 / udp=false 必须写 false，而不是缺失
func TestOfficialSSExplicitFalseUDP(t *testing.T) {
	userinfo := encodeURIBase64("aes-128-gcm:secret")

	for _, query := range []string{"udp=0", "udp=false"} {
		ps, err := parser.Parse("ss://" + userinfo + "@ss.example.com:8388?" + query + "#SS")
		if err != nil {
			t.Fatalf("解析失败(%s): %v", query, err)
		}
		v, exists := ps[0].ToMap()["udp"]
		if !exists {
			t.Fatalf("%s 时 udp 字段必须存在", query)
		}
		if v != false {
			t.Fatalf("%s 时 udp = %v, want false", query, v)
		}
	}
}

// encodeURIBase64 模拟 JS 的 Base64.encodeURI：URL 安全字母表且不带 padding。
func encodeURIBase64(s string) string {
	out := base64.URLEncoding.EncodeToString([]byte(s))
	for len(out) > 0 && out[len(out)-1] == '=' {
		out = out[:len(out)-1]
	}
	return out
}
