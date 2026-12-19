# R10 破坏项修复：④⑤⑥ 凭据剥离

## ④ 正则漏百分号编码键名

- save 落盘层与分享出口原各自用正则 `(?i)(\?|&)(token|api_key)=...`，
  `?%74oken=secret`（`%74`=`t`）不匹配而原样保留；网关 `c.Query("token")`
  解码后命中，故编码形态是活凭据。
- 修复：新增共用 helper `utils.IsCredentialQueryKey`（先 `url.PathUnescape`
  再与 token/api_key 大小写不敏感比对）与 `utils.StripCredentialQueryParams`
  （文本扫描时对每个候选键名先解码再判定，命中即整参删除）。save 的
  `stripProviderTokens` 与 share 的 `stripSharedTokenParams` 改为直接调用
  helper，删去两处正则，判定语义只有一份。
- 剥离细节：首参凭据删后若还有普通参数，其 `&` 改写为 `?`，避免 `?&`；
  键名遇 `?`/`/`/引号/空白即停，节点名里的 `token=abc` 不误伤（原有测试锁死）。

## ⑤ 网关 Token 变体双留

- 原 `rewriteOwnProviderTokens` 只 EqualFold 删除 api_key 别名，随后
  `q.Set("token", ...)` 只替换精确小写键，`?Token=OLD` 与新 token 双留。
- 修复：注入前用同一 helper 判定删尽 token 与 api_key 的全部大小写变体键
  （含编码形态，`url.Values` 的键已是解码后名，解码再比幂等），最后只
  `Set("token", ...)` 写一份小写。

## ⑥ 顺序锚点可被恒假包裹绕过

- 原锚点测试直接在原文下标判序，三行包进 `if false { ... }` 后下标序不变
  仍绿、运行期不执行。
- 修复（`app/fixes_r4_appcore_test.go`）：两道闸。(1) 字面闸：tryUpdateOnce
  函数体内出现恒假/恒真包裹字面（if false/if true/if 0==1/if 1==1/
  if !true/if !false）即红；(2) 规范化闸：`stripUnconditionalWraps` 剥壳后
  按实际可达语句序判 快照→defer恢复→清除，挪序/删 defer 照常红。
- 先红推导：探针把 `if false {}` 插进 tryUpdateOnce 的 clearProxy 块，
  `TestR4TryUpdateOnceRestoresProxyEnv` 立刻 FAIL（字面闸命中）；
  撤掉探针后复跑 PASS。updater.go 无残留（grep if false 为 0）。

## helper 落点

- 新文件 `utils/credentialstrip.go`（`IsCredentialQueryKey` +
  `StripCredentialQueryParams`）。
- 消费点：`save/save.go` stripProviderTokens、`app/share_handler.go`
  stripSharedTokenParams、`app/gateway.go` rewriteOwnProviderTokens。

## 测试

- 新增：`save/no_token_in_output_test.go` 2 子例（?%74oken=、编码 api_key；
  原有 10 子例全保留）、`utils/credentialstrip_test.go`
  `TestCredentialStripEncodedKey`、`app/provider_injection_test.go`
  `TestRewriteOwnProviderTokensRemovesTokenCaseVariants`（?Token=OLD 只剩
  一份小写 token 且保留 x=1；计数断言）、`app/universal_link_e2e_test.go`
  `TestStripSharedTokenParamsEncodedKey`。
- 过程中 utils 用例抓到「首参删后第二 token 被当普通参数留存」真 bug，
  已以 droppedFirst 语义修复并复跑绿。

## 验证结论

- `go build ./...` 退出 0；`go vet ./save/... ./app/... ./utils/...` 退出 0。
- `go test ./save/ -run TestStripProviderTokens -count=1` PASS；
  `go test ./utils/ -run TestCredentialStripEncodedKey -count=1` PASS；
  `go test ./app/ -run 'TestRewriteOwnProviderTokens|TestStripSharedTokenParams|TestR4TryUpdateOnceRestoresProxyEnv' -count=1` PASS。
- ⑥ 探针验红：恒假插入时 TEST FAIL (exit 1)，还原后 PASS。
- 写域：save/save.go、app/gateway.go、app/share_handler.go、
  utils/credentialstrip.go(+_test)、对应 *_test.go、
  app/fixes_r4_appcore_test.go。未碰 server.go 保存函数、frontend、
  cmd/subctl、config/group.go。未 commit。
