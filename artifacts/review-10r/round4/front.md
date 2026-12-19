# R4 前端修复（FRONTVIEW-01 / FRONTVIEW-02）

仅实施 decision-front.md 的两条 fix-now，未扩改其他条目，未 commit。

完成条数：2/2。

## FRONTVIEW-01（P1，未配块时预览七块 vs 落盘旧 switch）
- `config/config.go` `OriginDefaultConfig` 补默认七块（country→countryTag→index→speed→platform→isp→custom），顺序与 `namingPreviewCore.js` `DEFAULT_NAME_BLOCKS` 一致。`ResolveGroup`/`EffectiveNameBlocks`/迁移不动：用户 YAML 显式块（含显式 `[]`）经 Unmarshal 覆盖默认，迁移写过的块同样覆盖。
- `frontend/src/views/groups/GroupDetailDrawer.tsx`：`namingCount` 改为 `effectiveBlocks.length > 0 ? 1 : 0`；注释改述来源为后端 `OriginDefaultConfig` 全局默认（删「与后端迁移生成的结构一致」假话）。
- `frontend/src/views/groups/namingPreviewCore.js`：两处注释同步改述为 `OriginDefaultConfig` 默认七块真实来源。
- `config/name_blocks_test.go` 新增 `TestOriginDefaultNameBlocks`：断言以 `*OriginDefaultConfig` 为全局对空组 `ResolveGroup` 的 `EffectiveNameBlocks()` 恰为默认七块同序；组级显式 `[]` 仍覆盖为 nil；带自定义 `name-blocks` YAML 对默认值浅拷贝 Unmarshal 后恰为自定义 2 块（防 append 叠加）。

## FRONTVIEW-02（P1，免检时命名区死编辑+预览说谎）
- `frontend/src/views/groups/GroupDetailDrawer.tsx` 命名 `Section`：以已有 `checkAlive` 为门，`false` 时只渲染与探测区同样式的一行说明（「免检模式仅直连放行节点，命名与打标不生效」），整块折叠块编辑、分隔符与预览；`true` 时原样渲染。不改 `namingPreviewCore.js`/`namingFieldsFromDraft`。免检时块配置保留落盘（不写草稿），开测活即恢复，baseline/dirty 不受影响。

## 验证
- 后端：`go vet ./config/...` 通过（0）；`go test ./config/... -count=1` 全过（含新增 `TestOriginDefaultNameBlocks`）。
- 后端全量 `go build ./...` 失败 1 处，与本次无关：`proxy/group_fetch.go:7:2: "regexp" imported and not used`。该文件不在本轮写域（写域仅 config 默认块相关处、frontend 条目文件、构建脚本、dist 构建产物），且工作区在本次开工前已有大量其他子代理改动（含该文件），未顺手修复以免越界；`go build ./config/...` 与定向测试均绿。本文件失败需 lead 在集成时处理（删冗余 import 或恢复使用点）。
- 前端：`npx vite build` 成功（1612 modules，产物已写入 `webui/static/dist/`，且 grep 确认 bundle 含「命名与打标不生效」）；`npx tsc --noEmit` 退出 0（CLAUDE.md 记载的既有红灯 lucide `Github` 改名、main.tsx CSS side-effect import 未在本次复现，可能已在工作区其他改动中修复，未为此扩改任何文件）。
- 命名预览脚本：`node scripts/check-naming-preview.mjs` 通过 59 项，失败 0。
- 行尾：四改动文件 CR 计数均为 0，LF。

## 既有红灯说明
1. `go build ./...` 的 `proxy/group_fetch.go` 未用 import（既有工作区改动，本轮写域外）。
2. CLAUDE.md §32.5 记载的 tsc 既有红灯（lucide-react `Github` 图标改名、`main.tsx` CSS side-effect import 缺声明）本次未复现，`tsc --noEmit` 退出 0，未作任何处理。
