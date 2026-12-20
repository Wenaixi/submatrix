package app

// 本文件锁定 FIX-05 中「列表形态敏感键」与「重复键按序还原」两条修复
// （2026-12-04）。两者都在脱敏/还原这对函数里，必须正反向成对断言：
//
//	只断言「脱敏了」→ 把还原整个删掉也能通过；
//	只断言「还原了」→ 把脱敏整个删掉也能通过（因为没占位符可还原）。

import (
	"strings"
	"testing"
)

const recipientSample = `apprise-api-server: 'https://apprise.example/notify'
notify-title: '订阅检测'
recipient-url:
  - 'ntfy://mysecret-topic-abc'
  - 'tgram://1234567890:AAEfake-token/-1002149239223'
  - 'bark://api.day.app/BarkKey123'
other-key: keep-me
`

// 列表项的 token 必须被脱敏掉，且不能破坏 YAML 结构。
//
// 变异验证：把 redactConfigSecrets 末尾的 redactListSecrets(out) 去掉，
// 本测试立刻变红（能看到明文 topic）。
func TestRedactListSecretsMasksItems(t *testing.T) {
	got := redactConfigSecrets(recipientSample)

	// 三个真实凭据都不能出现
	for _, secret := range []string{"mysecret-topic-abc", "AAEfake-token", "BarkKey123"} {
		if strings.Contains(got, secret) {
			t.Fatalf("recipient-url 的凭据 %q 未被脱敏，实际输出:\n%s", secret, got)
		}
	}
	// 必须真的插入了占位符（而不是整段删掉）
	if n := strings.Count(got, redactedPlaceholder); n < 3 {
		t.Fatalf("应有 3 处占位符，实际 %d 处:\n%s", n, got)
	}
	// 列表结构必须保留：三条都还在 `  - ` 形态
	if n := strings.Count(got, "  - '"); n < 3 {
		t.Fatalf("列表项结构被破坏，实际:\n%s", got)
	}
	// 非敏感键不得被动
	if !strings.Contains(got, "other-key: keep-me") {
		t.Fatalf("非敏感键被误改:\n%s", got)
	}
	// 标量键仍在正常脱敏（回归）
	if !strings.Contains(got, "apprise-api-server: "+redactedPlaceholder) {
		t.Fatalf("标量键脱敏回归:\n%s", got)
	}
}

// 脱敏后原样提交回来，必须还原成原来的每一项 —— 且**顺序正确**。
//
// 这是 A2-06 的核心：三项各不同，若实现「取第一处套所有」，
// 第 2、3 项会变成第 1 项的值。
//
// 变异验证：把 restoreListSecrets 改成只取首值套全部，本测试变红。
func TestRestoreListSecretsKeepsOrder(t *testing.T) {
	redacted := redactConfigSecrets(recipientSample)
	got := mustRestore(t, redacted, recipientSample)

	// 还原后必须与原始值逐项一致（顺序不能错）
	for _, want := range []string{
		"ntfy://mysecret-topic-abc",
		"tgram://1234567890:AAEfake-token/-1002149239223",
		"bark://api.day.app/BarkKey123",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("还原后缺少 %q（可能是顺序错了）。实际:\n%s", want, got)
		}
	}
}

// 用户改了某一项的新明文：那一项按用户的来，其余照旧还原。
func TestRestoreListSecretsKeepsUserEditedItem(t *testing.T) {
	redacted := redactConfigSecrets(recipientSample)
	// 用户把第一项改成新 topic，其余保持占位符
	edited := strings.Replace(redacted, "- '"+redactedPlaceholder+"'", "- 'ntfy://new-topic-xyz'", 1)

	got := mustRestore(t, edited, recipientSample)

	if !strings.Contains(got, "new-topic-xyz") {
		t.Fatalf("用户编辑的项被覆盖了:\n%s", got)
	}
	// 第 2、3 项仍应正确还原
	if !strings.Contains(got, "AAEfake-token") || !strings.Contains(got, "BarkKey123") {
		t.Fatalf("未编辑的项还原失败:\n%s", got)
	}
}

// 多组各自的 share-password（同一标量键出现多次且值不同）
// 必须按出现顺序成对还原，不能全被改成第一处。
//
// 变异验证：把 restoreRedactedSecrets 的 collectScalarValues 改回
// FindStringSubmatch 单值，本测试变红。
func TestRestoreDuplicateScalarKeysInOrder(t *testing.T) {
	onDisk := `share-password: 'global-pw'
groups:
  - name: a
    share-password: 'pw-a'
  - name: b
    share-password: 'pw-b'
`
	submitted := `share-password: '***REDACTED***'
groups:
  - name: a
    share-password: '***REDACTED***'
  - name: b
    share-password: '***REDACTED***'
`
	got := mustRestore(t, submitted, onDisk)

	// 三处必须各自还原成对应值，且顺序不能串。
	// 用游标向后搜索：每找到一处就推进游标，保证「pw-b 出现在 pw-a 之后」。
	cursor := 0
	for _, w := range []string{"global-pw", "pw-a", "pw-b"} {
		needle := "'" + w + "'"
		p := strings.Index(got[cursor:], needle)
		if p < 0 {
			t.Fatalf("从位置 %d 起未找到 %q，顺序错了。结果:\n%s", cursor, needle, got)
		}
		cursor += p + len(needle)
	}
	if strings.Contains(got, redactedPlaceholder) {
		t.Fatalf("仍有未还原的占位符:\n%s", got)
	}
}

// NEW-1：提交的列表条目数与磁盘不一致时，绝不能按位置硬配。
//
// 旧实现的两个后果（都可构造）：
//  1. 顶部新增一项：[NEW, P, P] 对磁盘 [A, B] → 第二个 P 越界，被原样写回
//     字面占位符（带引号，是合法 YAML，预检不会拒绝），A 渠道永久丢失；
//  2. 删掉一项：剩下的占位符被成对到错误的磁盘值。
//
// 这条测试先断言「结果里不得残留占位符」，旧实现会失败；
// 新实现改为返回错误，由 updateConfig 回 400 并点名该键。
func TestRestoreListSecretsRejectsCountMismatch(t *testing.T) {
	onDisk := "recipient-url:\n  - 'ntfy://a'\n  - 'tgram://b'\n"
	for _, submitted := range []string{
		// 顶部新增一项
		"recipient-url:\n  - 'ntfy://new'\n  - '" + redactedPlaceholder + "'\n  - '" + redactedPlaceholder + "'\n",
		// 删掉一项
		"recipient-url:\n  - '" + redactedPlaceholder + "'\n",
	} {
		got, err := restoreRedactedSecrets(submitted, onDisk)
		if err == nil {
			t.Fatalf("条目数不一致时必须显式报错。输入:\n%s\n输出:\n%s", submitted, got)
		}
		if !strings.Contains(err.Error(), "recipient-url") {
			t.Fatalf("错误信息应点名该键: %v", err)
		}
	}
}

// 条目数不一致但没有任何占位符（用户把所有项都改成了新值）时不报错：
// 不存在待还原的凭据，也就不存在错配风险。
func TestRestoreListSecretsAllowsFullRewrite(t *testing.T) {
	onDisk := "recipient-url:\n  - 'ntfy://a'\n  - 'tgram://b'\n"
	submitted := "recipient-url:\n  - 'ntfy://x'\n"
	got, err := restoreRedactedSecrets(submitted, onDisk)
	if err != nil {
		t.Fatalf("全部条目都是用户新值时应放行: %v", err)
	}
	if !strings.Contains(got, "ntfy://x") {
		t.Fatalf("用户新值被覆盖:\n%s", got)
	}
}

// 脱敏与还原必须成对：脱敏后的文本经还原应能重新通过 YAML 解析。
// 这条守的是「前端原样带回整份文本」这条真实链路。
func TestRedactRestoreListRoundTripsSubmittable(t *testing.T) {
	redacted := redactConfigSecrets(recipientSample)
	// 模拟前端把脱敏文本原样提交回来（不做任何编辑）
	// 再走还原：结果必须等于磁盘原文（逐字节）
	got := mustRestore(t, redacted, recipientSample)
	if got != recipientSample {
		t.Fatalf("脱敏→还原不是恒等变换。\n原文:\n%s\n往返:\n%s", recipientSample, got)
	}
}
