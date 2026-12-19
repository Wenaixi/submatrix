# R8 残留修复 — glue-front NEW-1（nil name-blocks 落盘回写）

依据：`round7/glue-front.md` NEW-1（confirmed P1）+ `round6/glue-front.md` FRONTVIEW-01/NEW-1。
工作目录 `D:\newC\work\submatrix`。未 commit。

## 修了什么

丢失点唯一在后端落盘跳：前端保存发 `null`/省略、绑定得 `nil`（不丢信息），
`marshalGroupsBlock`（`app/config_migrate.go:1159`，save `:1786` 与 toggle `:1923`
共用）因 `NameBlocks` tag 无 `omitempty`（`config/group.go:242`）把 nil 写成
`name-blocks: []`，重载后翻成显式空、冲掉默认七块继承。前端未改。

修法（选后端落盘层，改动最小且探针可证）：

- 否决 tag 加 `omitempty`：实测 goccy 对空非 nil 切片同样省略，显式空会变
  未配（`len==0` 命中省略），三态被压平——正是要避的坑（见 §三态）。
- `marshalGroupsBlock` 首轮 Marshal 后调 `dropNilNameBlocksKeys`：仅当存在
  `NameBlocks==nil` 的组时，把该轮输出解为 `[]map[string]any`，按组下标删掉
  nil 组的 `name-blocks` 键再重序列化；无 nil 组原样返回（文本与改动前逐字一致）。
  显式空（非 nil、len 0）与自定义列表不命中删除，照常写出。
- 未动 `config/group.go` tag、未动前端：前端 `null`→Go `nil`、GET 下发 `null`
  →抽屉「未配」三态链已证不丢（round7 探针），改前端发 sentinel 是多余面。

## 探针证据（先红后绿）

新增 `app/name_blocks_persist_test.go::TestMarshalGroupsBlockPreservesNameBlocksTriState`
（可先红）：构造 nil/显式空/自定义三组 → `marshalGroupsBlock` → 断言块内
`name-blocks:` 仅 2 处 → Unmarshal 回读三组并 `ResolveGroup(*OriginDefaultConfig)`：

- 改前：3 处 `name-blocks:`，nil 组回读非 nil 空、EffectiveNameBlocks 为 nil
  （断言失败，红）。
- 改后（重载后值）：nil 组 `NameBlocks==nil`、`len(EffectiveNameBlocks())==7`
  （默认七块，绿）；显式空组非 nil 空、`EffectiveNameBlocks()==nil`；
  自定义组 1 块 `country` 原样。保存入口与 toggle 入口共用该函数，两入口同治。

## 三态是否保住

保住。nil→省略键→重载 nil→继承默认七块；显式 `[]`→写 `name-blocks: []`→
非 nil 空→覆盖走旧规则；非空→块列表原样。存量已落盘的显式空不受影响
（读路径本就区分 nil/非 nil）。

## 验证命令结果

- `PATH + go1.26.5 go build ./...` → 通过
- `go test ./app/ -run 'TestMarshalGroupsBlockPreservesNameBlocksTriState|TestMarshalGroupsBlockParses|TestReplaceTopLevelSection'` → PASS（4 条）
- `go vet ./app/ ./config/` → 无输出
- `cd frontend && npx vite build` → 1612 modules 成功（dist 仅经此生成）
- `node scripts/check-naming-preview.mjs` → 59 项全过
- `git diff --ignore-all-space --stat -- app/config_migrate.go` → 52 行内；
  两文件 CR 计数 0（LF）。仓库其余大 diff 为既有未提交改动，非本轮引入。

skipped: 前端发送侧改动与 tag 改动——证据证明丢失只在落盘跳，后端删键即闭环；
若将来出现新的 groups 写盘入口，须走 `marshalGroupsBlock` 才能不复发。
