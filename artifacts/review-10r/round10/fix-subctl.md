# R10 破坏项修复：subctl 保存路径 NameBlocks 三态（adversarial ①）

## 缺陷

round8 已在 WebUI 写路径（`app/config_migrate.go:1165 marshalGroupsBlock`
→ `dropNilNameBlocksKeys`）修掉「nil 组落盘被写成 `name-blocks: []`、重载后
非 nil 空、默认七块继承丢失」。但 subctl 是第二写盘入口：
`cmd/subctl/main.go:101 saveConfig` 对整份 `*config.Config` 直接
`yaml.Marshal`，`config/group.go:242 NameBlocks` tag 无 omitempty，
goccy 把 nil 切片写成 `name-blocks: []`。任意一次 `subctl set` 或
`subctl groups toggle`（两者都只经 `saveConfig` 落盘，`config_cmds.go:377,447`）
即把未配组洗成显式空，`ResolveGroup` 不再继承全局默认七块（effLen 7→0），
且二次往返稳定停在错误态。

## 修法与落点理由

- **落点：`cmd/subctl/main.go saveConfig`**（set/toggle 共用的唯一写盘函数，
  grep 确认 subctl 无第二条 Marshal/WriteFile 落盘路径），在整份 Marshal
  之后、写临时文件之前加一步同口径删键 `dropNilNameBlocksKeys(data, cfg.Groups)`。
- **不给 tag 加 omitempty**：omitempty 对 nil 与显式空切片（len==0）一视同仁，
  会连「本组不用块」的显式空一并省略，三态压平——`marshalGroupsBlock`
  注释（app/config_migrate.go:1160-1164）已写明此理由，本轮复核成立，不动 tag。
- **实现与 app 侧同判据、改整份形态**：app 侧解 `struct{Groups []map[string]any}`
  是因为它的输出只有 groups 一段；subctl 是整份配置，故解 `map[string]any`
  保留全部顶层键，只删 nil 组的 `name-blocks` 键后整份重序列化。
  无 nil 组时原样返回。实测踩过一格：goccy 把 `map[string]any` 里的序列解成
  `[]any`（元素 `map[string]any`），探针断言 `[]map[string]any` 必然失败；
  已按 `[]any` 实现并留注释。
- 不碰 `app/server.go`、frontend、check/save/proxy；`config/group.go` 未改。

## 先红推导（回归测试）

新增 `cmd/subctl/saveconfig_nameblocks_test.go`
`TestSaveConfigPreservesNameBlocksTriState`：写三组配置（未配 / 显式空 /
自定义 country 块）→ `loadConfig` → 改一个无关字段 → `saveConfig` →
`loadConfig` 重载断言。

- 改前（先红实测）：`saveconfig_nameblocks_test.go:46 未配组重载后应为 nil，
  实际 []config.NameBlock{}`；`:49 未配组应继承默认七块，实际 len=0 []`。
  显式空与自定义两态不坏，与 adversarial 探针一致。
- 改后（转绿）：未配组 nil 且 `EffectiveNameBlocks` len=7；显式空非 nil 空
  且 eff 为 nil；自定义 1 块 country 原样。输出中 `name-blocks:` 共 3 处
  （顶层全局默认块 + 显式空组 + 自定义组），未配组无此键。

## 验证结果

```
PATH 加 C:/Users/Administrator/sdk/go1.26.5/bin 后：
go build ./...                                            → BUILD_OK
go vet ./cmd/... ./config/...                             → VET_OK
go test ./cmd/... ./config/ -count=1                      → ok cmd/subctl, ok config
go test ./cmd/subctl/ -run TestSaveConfigPreservesNameBlocksTriState -count=1 -v → PASS
```

行尾：`main.go`、新测试文件 CR 计数均为 0（LF）。工作树中另有前期未提交改动
（GLUE-9 等），本条只新增本修复两处与一个测试文件。未 commit。
