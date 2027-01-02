# subctl 无头运维

`subctl` 的源码随仓库提供，需要自行构建（`go build ./cmd/subctl`）；官方 Docker 镜像与 Release 归档当前不包含它。它适合容器、服务器或没有浏览器的环境：读取、校验、修改 `config.yaml`，不必打开 WebUI。

## 基本用法

```bash
subctl -c /path/to/config.yaml <命令>
```

`-c`（别名 `--config`）默认 `config/config.yaml`。所有命令都支持这一全局参数。

## 命令一览

| 命令 | 作用 |
| --- | --- |
| `validate` | 校验配置语法与字段约束，打印摘要 |
| `get <路径>` | 读取一个配置值 |
| `set <路径> <值>` | 写入一个配置值 |
| `groups list` | 列出显式 `groups` 中的分组（状态、优先级、测活/测速、规则预设、URL 数） |
| `groups toggle <组名> <true\|false>` | 启用或禁用显式 `groups` 中的分组 |
| `presets` | 列出八种规则预设与显式 `groups` 中各组的当前预设 |

`groups list`、`groups toggle`、`presets` 与 `validate` 的分组统计只遍历配置里显式写出的 `groups`。如果配置只有旧的全局 `sub-urls`，运行时仍会合成一个隐式的 `default` 组参与检测与分发，但 `subctl` 不显示它、计数也不包含它，`groups toggle default` 会返回未找到组。这类配置请在 WebUI 分组页按只读提示确认迁移为显式分组（或先保存显式组配置），再使用 `subctl` 管理分组。

`groups list` 的测活/测速列显示组字段的原始三态取值（未配置时按 `true` 显示），不是按全局配置解析后的继承值；URL 数只统计 `urls`，不含本地导入内容。

路径语法是点号分段加切片下标，例如：

```bash
subctl get groups.0.name
subctl get groups.2.urls.0
subctl set groups.0.timeout 12000
subctl set groups.1.rule-preset mrs
```

路径段可以用 Go 字段名（大小写不敏感）或 YAML tag。带连字符的 YAML tag 需按原样书写，例如 `rule-preset`、`name-blocks`；`rule_preset` 这类下划线写法不匹配。

## validate

```bash
subctl validate
```

输出包括监听端口、脱敏后的鉴权凭据、订阅链接条数、分组数量与启用数量，以及逐条问题。订阅链接条数、分组数量与启用数量只统计全局 `sub-urls`/`sub-urls-remote` 和显式 `groups`，不含运行时合成的隐式 `default` 组。

退出码区分三种情况，便于脚本 / CI 判断：

| 退出码 | 含义 |
| --- | --- |
| 0 | 校验通过 |
| 1 | 配置读不出来（文件缺失、YAML 语法错误） |
| 2 | 能解析，但内容不合格（组名非法或重名、预设未知、URL 非法等） |

已知凭据字段会以掩码打印；订阅 URL 的 query 与 userinfo 会被剥离，但路径中的自定义令牌不会被识别。对外粘贴前仍需自行检查。

## get 与 set

`get` 是通用配置读取，范围不限于显式 `groups`；上文只列显式分组的限制针对 `groups list`、`groups toggle`、`presets` 与 `validate` 的分组计数等命令。

默认对敏感值（`api-key`、`subscription-key`、各类密码与 token、通知地址、本地导入内容等）打码，并对 URL 去掉 query 与 userinfo。以下路径使用 `--raw` 会直接输出未脱敏的明文，包括敏感值：

- 无参 `get --raw`、`groups`、`groups.N`；
- 所有末段是数字下标（经 `strconv.Atoi` 判为整数）的路径，不限于 `groups`，如 `recipient-url.0`、`groups.0.urls.0`、`groups.0.name-blocks.0.type`、`platforms.0`。即使值是单一标量也会明文输出。

只有路径末段不是整数下标，且不属于无参或上述整段容器，如 `recipient-url`、`sub-urls`、`api-key`、`groups.0.name`、`groups.0.urls`，才继续按普通字段路径脱敏或剥 query；这些路径即使加 `--raw` 也不明文。明文可能留在终端历史或日志里，输出前请确认。

`set` 支持的值形态：

- 布尔：`true` / `false`
- 整数：`8199`、`12000`
- 字符串：直接写
- 字符串列表：YAML 片段可写成 `["a", "b"]`，或写 `[]` 清空列表；登记为逗号列表的字段可直接输入逗号分隔的字符串（如 `urls`）。整表写入不会按值中的逗号主动拆列（如 `filter-protocols`、`name-blocks` 的 type 值），未登记为逗号列表的字段，直接输入的文本只写入一个元素。
- YAML 片段：如 `subctl set groups.0.name-blocks '[{type: country}, {type: index}]'`
- 组级 `*string` 三态字段可以显式写空串（如 `groups.0.separator ''`、`groups.0.fetch-proxy ''`），表示本组显式空值而非继承；`*bool`、`*int` 等字段写空串或 `null`/`~` 会清为继承（置空指针），不能表示显式 `false`/`0`。

写入前会校验监听端口、`public-url`、全局枚举（`name-blocks`、`isp-mode`、`progress-mode`、`s3-bucket-lookup`、`platforms`）、无分组时的全局 `sub-urls`/`sub-urls-remote`、组名合法且不重名、组内 URL、组级 `rule-preset` 与 `isp-mode`、命名块类型，并要求至少存在一个订阅来源。任一项失败即中止，不落盘。

与 WebUI 保存的校验差异：

- `subctl` 放行禁用且无订阅来源的组，不校验 `share-password` 强度，也不检查 `local-content` 是否超过 8MB 上限。
- WebUI 整份保存（`/api/config`）要求非空 `share-password` 至少 12 位，允许空 `groups` 或无来源的未完成配置；但只要配置里有组，该组必须有 URL 或本地内容，并校验本地内容不超过 8MB。
- WebUI 分组保存（`/api/groups`）要求至少保留一个分组，且每组必须有 URL 或本地内容。

改名（`groups.N.name`）后订阅端点 `/group/<新名>/` 立即变名。旧组的默认分享仍指向旧目录，`subctl` 只打印警告、不迁移；新组的默认分享要等下次启动才补齐。需要同步迁移默认分享时，请改用 WebUI 保存。

## 写入磁盘的方式与限制

- 写前先备份为 `config.yaml.bak.<时间戳>`，再以同目录临时文件 + 原子替换落盘，不会留下半截文件。
- **会丢失注释与键序**：`subctl` 用结构体往返序列化，原文件的注释不会保留。介意注释时请改用文本编辑器，或在改动后从备份恢复注释。
- 若原配置含有程序不认识的键，`subctl` 会拒绝保存并指名路径，不会静默丢掉。例外是本次 `set` 显式覆盖的 map/切片路径，以及已知的零值省略键（如 `priority: 0`）：前者按新值整体替换，后者在结构体往返时被省略。
- 与正在运行的服务并发写同一文件时是「后写者覆盖」：进程内的写锁管不到另一个进程。建议避开检测或保存的时刻，或先停服务再改。

## 典型场景

在宿主机上修改挂载目录里的配置，再交给容器热重载：

```bash
subctl -c ./config/config.yaml set groups.0.timeout 12000
subctl -c ./config/config.yaml validate
```

CI 里把配置当检查项：

```bash
subctl validate || echo "配置有问题，退出码 $?"
```

切换规则预设：

```bash
subctl presets
subctl set groups.0.rule-preset mrs
```

这些命令中的 `groups` 都指显式分组；旧配置只有 `sub-urls` 时，先按上文在 WebUI 完成迁移。

修改后的配置由主程序热重载（每 3 秒轮询一次，检测进行中会等到本轮结束）。在 Docker Desktop + Windows 挂载目录下如果迟迟不生效，重启容器一次。
