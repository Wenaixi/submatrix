# R10 平台修复报告（② X / ③ Netflix / PLATFORM-5 Gemini）

- 范围：`check/platform/x.go`、`check/platform/netflix.go`、`check/platform/regression_test.go`（断言）、`check/platform/gemini.go`（仅核查，未改）。未 commit。
- 依据：`artifacts/review-10r/round10/adversarial.md` broken ②（PLATFORM-6 X）、③（Netflix）与「最接近被推翻」条（PLATFORM-5 Gemini 降级）。

## 完成项

### ② X guest_token 空白串假阳性（PLATFORM-6）

- 根因：`x.go:59` 只判 `payload.GuestToken == ""`，`{"guest_token":"  "}` 通过。
- 改法（最小 diff）：判据改为 `strings.TrimSpace(payload.GuestToken) == ""`，新增 `strings` 导入；其余判定/重试语义不变。
- 反例断言：`TestCheckXStatusSemantics` 新增子例 `200 空白 token`（`{"guest_token":"  "}` → `(false,nil)`）。改前亲跑红：`ok=true, want false`；改后绿。

### ③ Netflix 空正文 / 封锁语变体假阳性

- 根因：`netflix.go:55-70` 为「200 + 落地路径含片名 + 正文不含两条固定英文封锁语」= 缺证据即解锁。探针：200 片名路径空正文 → true；正文 `Your country does not support` 变体 → true。
- 改法（最小修正，不重写判定语义）：
  1. 正文为空（`TrimSpace` 后为空）即返回 `(false,nil)`，对齐 OpenAI 侧「要求正向证据」口径；正常片名页正文非空，不受影响。
  2. 封锁语标记新增一条 `"does not support"`（小写比较，与既有两条同风格；覆盖 adversarial 变体 `Your country does not support this title`）。未引入新机制、未改落地 URL 与状态码判据。
- 反例断言：`TestCheckNetflixDetectsGeoBlockPage` 新增 `200 空正文` → false、`200 封锁语变体` → false。改前亲跑红：两子例均 `got true, want false`；改后绿。既有子例（地区提示页/正常片名页/被踢回首页/404）不变。

## 记账项

### PLATFORM-5 Gemini 降级：不可达内部路径，只记账不改行为

- adversarial 证据：`CheckGeminiByCountry("XX")` → `{Region:XX, Access:Normal}`、`toAlpha2("XX")` → `"None"`（`countries.ByName` 接受非 ISO 两字母串且不判 Unknown），直调即假解锁。
- 可达性核查（亲读）：
  - `CheckGeminiByCountry` 现行唯一喂入：`check/check.go:1587,1594` 的 `job.GoogleCountry`，且两处均有 `job.GoogleCountry != ""` 守卫、仅在 `ErrGeminiRegionBlocked`(451)/`ErrGeminiBotDetected` 时进入。
  - `job.GoogleCountry` 唯一赋值：`check/check.go:1434-1435` ← `GetGoogleCountry`（`check/platform/google_loc.go:19-56`）。该函数对 policies 页 alpha-3 用 `countries.ByName`：known → 返回真 alpha-2；Unknown → 原样返回三字母串。
  - 三字母串喂入 `CheckGeminiByCountry` 时 `ByName` 必 Unknown → 空结论（fail-closed）。垃圾两字母形态在现行可达图不可达，`toAlpha2` 的 `"None"` 产物同样无人消费（`CheckGemini` 主路径 `region` 仅查 `euMembers`/`blockedRegions[a3]`，由正则 `[A-Z]{3}` 限定）。
- 结论：按任务口径「喂入为不可达的内部降级路径则只记账不改行为」，`gemini.go` 零改动。潜伏风险记账：任一未来调用方若直接以原始地区串（如原始国家名/任意两字母）调用 `CheckGeminiByCountry`/`toAlpha2`，会当场假解锁；接线改动时应先在函数入口加 ISO alpha-2 严格校验（长度 2 且全大写字母且 `ByName(...).Alpha2()==入参`）。`TestR4GeminiUnknownIsNoConclusion` 现行断言（XAA→空、CN→Blocked、US→Normal、空→空）保持绿。

## 验证结论

在 `D:\newC\work\submatrix`，PATH 加 `C:/Users/Administrator/sdk/go1.26.5/bin`：

| 命令 | 结果 |
|---|---|
| 改前红证：`go test ./check/platform/ -run 'TestCheckXStatusSemantics\|TestCheckNetflixDetectsGeoBlockPage' -count=1 -v` | FAIL：3 子例红（X 空白 token、Netflix 空正文、Netflix 封锁语变体均 `got true, want false`），其余子例 PASS |
| `go build ./check/platform/...` | PASS |
| `go vet ./check/platform/...` | PASS（无输出） |
| `go test ./check/platform/ -run 'TestCheckXStatusSemantics\|TestCheckNetflixDetectsGeoBlockPage\|TestR4CheckXPostBearer\|TestR4GeminiUnknownIsNoConclusion' -count=1 -v` | PASS（全子例绿，含新增空白 token / 空正文 / 封锁语变体） |
| `go build ./...` | FAIL（与本次写域无关，见归因） |

- `go build ./...` 失败归因：`app/share_handler.go:12:2: "regexp" imported and not used`。该文件不在本轮写域内，`git diff` 显示其 `regexp` 导入删除系既有并行改动（工作树在开工前已含大量未提交改动），与 x.go/netflix.go/regression_test.go 三处改动无因果关系。本轮写域文件单独 build/vet/test 全绿，无外网测试失败（live 测试为环境门控 Skip，未纳入本轮定向运行）。
- 行尾：`x.go`、`netflix.go`、`regression_test.go` CR 计数均为 0（LF 保持）。
