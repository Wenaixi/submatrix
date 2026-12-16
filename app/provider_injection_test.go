package app

import (
	"strings"
	"testing"
)

// TestRewriteOwnProviderTokensInjectsWhenMissing 锁定凭据注入语义：
// 盘上文件不含 token 时，网关下载期必须注入当前订阅凭据；
// 已有旧 token 时必须替换为当前凭据；第三方 provider 的 token 原样保留。
func TestRewriteOwnProviderTokensInjectsWhenMissing(t *testing.T) {
	in := "    url: \"https://ex.example/group/mtf/all.yaml\"\n" +
		"    url: \"https://ex.example/group/mtf/all.yaml?token=OLD&x=1\"\n" +
		"    url: \"https://rules.example/blackmatrix7/Google.yaml?token=KEEP\"\n"
	got := rewriteOwnProviderTokens(in, "https://ex.example/group/", "NEWKEY")

	if !strings.Contains(got, "all.yaml?token=NEWKEY\"") {
		t.Fatalf("盘上无 token 时应注入当前凭据，得到:\n%s", got)
	}
	if strings.Contains(got, "token=OLD") || !strings.Contains(got, "x=1") {
		t.Fatalf("旧 token 应被替换且其余参数保留，得到:\n%s", got)
	}
	if !strings.Contains(got, "token=KEEP") {
		t.Fatalf("第三方 provider token 不得改动，得到:\n%s", got)
	}
}

// TestRewriteOwnProviderTokensBareURL 锁定无引号形态：goccy 序列化后的
// 纯 URL（无引号）同样必须注入（126 模板落盘实测形态）。
func TestRewriteOwnProviderTokensBareURL(t *testing.T) {
	in := "    url: http://127.0.0.1:18299/group/g1/all.yaml\n"
	got := rewriteOwnProviderTokens(in, "http://127.0.0.1:18299/group/", "NEWKEY")
	if !strings.Contains(got, "all.yaml?token=NEWKEY") {
		t.Fatalf("无引号直链应注入，得到:\n%s", got)
	}
}

// TestRewriteOwnProviderTokensKeepsFragment 锁定 #片段保留：
// 订阅链接形态 .../group/<组>/all.yaml?token=…#组名，注入不得吞掉片段。
func TestRewriteOwnProviderTokensKeepsFragment(t *testing.T) {
	in := "    url: \"https://ex.example/group/mtf/all.yaml#mtf\"\n"
	got := rewriteOwnProviderTokens(in, "https://ex.example/group/", "NEWKEY")
	if !strings.Contains(got, "all.yaml?token=NEWKEY#mtf") {
		t.Fatalf("#片段应保留且 token 注入在片段之前，得到:\n%s", got)
	}
}

// TestRewriteOwnProviderTokensRemovesAPIKeyAlias 锁定别名清理（W-04）：
// 盘上直链若用 ?api_key=旧值 形态，只 Set("token") 会留下旧凭据与新
// token 并存。注入前必须删掉 api_key（含大小写变体），只留当前凭据。
func TestRewriteOwnProviderTokensRemovesTokenCaseVariants(t *testing.T) {
	in := "    url: \"https://ex.example/group/mtf/all.yaml?Token=OLD&x=1\"\n"
	got := rewriteOwnProviderTokens(in, "https://ex.example/group/", "NEWKEY")
	if strings.Contains(got, "OLD") || strings.Contains(got, "Token=") {
		t.Fatalf("Token 大小写变体必须删尽，得到:\n%s", got)
	}
	if strings.Count(got, "token=NEWKEY") != 1 || !strings.Contains(got, "x=1") {
		t.Fatalf("应只剩一份小写 token 且保留其余参数，得到:\n%s", got)
	}
}

func TestRewriteOwnProviderTokensRemovesAPIKeyAlias(t *testing.T) {
	in := "    url: \"https://ex.example/group/mtf/all.yaml?API_KEY=OLDAPI&x=1\"\n"
	got := rewriteOwnProviderTokens(in, "https://ex.example/group/", "NEWKEY")
	if strings.Contains(got, "OLDAPI") || strings.Contains(strings.ToUpper(got), "API_KEY=") {
		t.Fatalf("api_key 别名（含大小写变体）必须被删除，得到:\n%s", got)
	}
	if !strings.Contains(got, "token=NEWKEY") || !strings.Contains(got, "x=1") {
		t.Fatalf("应只剩当前 token 且其余参数保留，得到:\n%s", got)
	}
}
