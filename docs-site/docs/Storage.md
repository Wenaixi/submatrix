# 保存方法配置

检测结果始终保存在本地。远端保存字段（R2 / Gist / WebDAV / S3）配置项保留，但当前未接入调度，实际仅 local 生效。

## 本地产物

默认输出目录是可执行文件同级的 `output/`；若配置文件位于非默认位置，输出目录跟随配置文件所在目录，也可以用 `output-dir` 显式指定。

```text
output/
├── groups/<组名>/
│   ├── all.yaml        可用节点（客户端直用）
│   ├── all-raw.yaml    全量节点（含被协议过滤的节点）
│   ├── mihomo.yaml     规则 + 节点（落盘不含订阅凭据）
│   ├── history.yaml    历史评分池（含上游订阅地址，不对外分发）
│   ├── nodes-view.json 前端节点明细载荷（内部视图，不对外分发）
│   ├── surge.conf      Surge
│   ├── loon.conf       Loon
│   ├── qx.conf         Quantumult X
│   ├── singbox.json    sing-box
│   ├── stash.yaml      Stash
│   ├── egern.yaml      Egern
│   └── *.prev / *.prev2  组产物的上一版、上上版备份（写入组内文件时生成）
├── stats/
│   ├── subs-filter.yaml    订阅质量统计
│   └── subs-analysis.yaml  节点质量分析报告
├── sub/               加密分享目录（/sub 与 /share 根路径）
├── more/              无鉴权公开目录（/more）
├── shares.json        分享记录（含分享码，0600）
└── share_stats.json   分享拉取统计
```

每组目录里的文件清单详见 [订阅使用方法](Subscriptions)。

## 远端保存的现状

`save-method` 为保留字段：R2、Gist、WebDAV、S3 的上传实现仍在 `save/method/` 里，但当前未接入调度，检测流程不会调用它们，配置了也不会上传（实际仅 local 生效）。以下链接只作为部署参考：

- R2：[R2 保存方法](method-r2)
- Gist：[Gist 保存方法](method-gist)
- WebDAV：[WebDAV 保存方法](method-webdav)
- S3：使用 `s3-endpoint`、`s3-access-id`、`s3-secret-key`、`s3-bucket`、`s3-use-ssl`、`s3-bucket-lookup` 配置，同样未接入调度。

## 取回产物

远端保存不可用时，产物通过本机的订阅端点与分享端点分发，不需要额外端口：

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
