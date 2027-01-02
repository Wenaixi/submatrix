# 保存方法配置

检测结果保存在本地。远端保存（R2 / Gist / WebDAV / S3）的字段保留，但当前未接入调度，实际只有 `local` 生效。

## 本地产物

默认输出目录是可执行文件同级的 `output/`；若配置文件位于非默认位置，输出目录跟随配置文件所在目录，也可以用 `output-dir` 显式指定。

```text
output/
├── groups/<组名>/
│   ├── all.yaml        可用节点（客户端直用）
│   ├── all-raw.yaml    全量原始节点（alive + skipped + slow）
│   ├── mihomo.yaml     规则 + 节点（落盘不含订阅凭据）
│   ├── history.yaml    历史评分池（含上游订阅地址，不对外分发）
│   ├── nodes-view.json 前端节点明细载荷（内部视图，不对外分发）
│   ├── surge.conf      Surge
│   ├── loon.conf       Loon
│   ├── qx.conf         Quantumult X
│   ├── singbox.json    sing-box
│   ├── stash.yaml      Stash
│   ├── egern.yaml      Egern
│   └── *.prev / *.prev2  内容变化时的上一版、上上版备份
├── stats/
│   ├── subs-filter.yaml    订阅质量统计
│   └── subs-analysis.yaml  节点质量分析报告
├── sub/               加密分享目录（/sub 与 /share 根路径）
├── more/              无鉴权公开目录（/more）
├── shares.json        分享记录（含分享码，0600）
└── share_stats.json   分享拉取统计
```

`all-raw.yaml` 包含 `alive`、`skipped`、`slow` 三类节点，也就是协议过滤、地区过滤、端口校验跳过的节点，以及速度低于门槛的节点。

`*.prev` / `*.prev2` 只在写入不同内容时生成，并移存已有旧文件为最近两版备份。`nodes-view.json` 内容相同也会刷新，但因不再移存旧文件，这类刷新不生成新的 `.prev`。只有走 `writeGroupFile` 的文件有这组备份：`all.yaml`、`mihomo.yaml`、`all-raw.yaml`、`nodes-view.json`、`history.yaml`。六种多格式转换文件不走这组备份。

每组目录里的文件清单详见 [订阅使用方法](Subscriptions)。

## 远端保存的现状

`save-method` 为保留字段。R2、Gist、WebDAV、S3 的上传实现仍在 `save/method/`，当前没有生产调用点。以下链接只作为部署参考：

- R2：[R2 保存方法](method-r2)
- Gist：[Gist 保存方法](method-gist)
- WebDAV：[WebDAV 保存方法](method-webdav)
- S3：使用 `s3-endpoint`、`s3-access-id`、`s3-secret-key`、`s3-bucket`、`s3-use-ssl`、`s3-bucket-lookup` 配置。

## 取回产物

远端保存未接入时，产物通过本机的订阅端点与分享端点分发，不需要额外端口：

```text
http://<地址>/group/<组名>/all.yaml?token=<subscription-key>
http://<地址>/share/<分享码>
```

完整的分发文件与鉴权口径见 [订阅使用方法](Subscriptions) 与 [鉴权、凭据与访问控制](Security)。

## 无头修改

以下示例假设已经自行构建 `subctl`（`go build ./cmd/subctl`）；官方 Docker 镜像与 Release 归档当前不包含它。

```bash
subctl get save-method
subctl validate
```

`subctl` 会备份并原子写入配置，详见 [subctl 无头运维](subctl)。
