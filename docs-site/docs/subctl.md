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
| `validate` | 校验语法与关键字段，打印摘要 |
| `get <路径>` | 读取一个配置值 |
| `set <路径> <值>` | 写入一个配置值 |
| `groups list` | 列出所有分组（状态、优先级、测活/测速、规则预设、URL 数） |
| `groups toggle <组名> <true\|false>` | 启用或禁用分组 |
| `presets` | 列出八种规则预设与各组当前预设 |

路径语法是点号分段加切片下标，例如：

```bash
subctl get groups.0.name
subctl get groups.2.urls.0
subctl set groups.0.timeout 12000
subctl set groups.1.rule-preset mrs
```

Go 字段名对大小写不敏感（`name` 与 `Name` 等价）；带连字符的 YAML 键必须按原样书写，例如 `rule-preset`、`name-blocks`。

## validate

```bash
subctl validate
```

输出包括监听端口、脱敏后的鉴权凭据、订阅链接条数、分组数量与启用数量，以及逐条问题。

退出码区分三种情况，便于脚本 / CI 判断：

| 退出码 | 含义 |
| --- | --- |
| 0 | 校验通过 |
| 1 | 配置读不出来（文件缺失、YAML 语法错误） |
| 2 | 能解析，但内容不合格（组名非法或重名、预设未知、URL 非法等） |

已知凭据字段会以掩码打印；订阅 URL 的 query 与 userinfo 会被剥离，但路径中的自定义令牌不会被识别。对外粘贴前仍需自行检查。

## get 与 set

`get` 默认对敏感值（api-key、subscription-key、各类密码与 token、通知地址、本地导入内容等）打码。要查看整段或容器路径的原始配置，需显式加 `--raw`，它会明文输出包括敏感值在内的完整内容，注意终端历史；单键标量路径即使加 `--raw` 仍按掩码输出。

`set` 支持的值形态：

- 布尔：`true` / `false`
- 整数：`8199`、`12000`
- 字符串：直接写
- 字符串列表：部分字段支持逗号分隔（如 `urls`、`platforms`、`filter-protocols`），其余列表字段请使用 YAML 片段
- YAML 片段：如 `subctl set groups.0.name-blocks '[{type: country}, {type: index}]'`
- 组级三态字段可以显式写空串（如 `groups.0.separator ''`），表示「本组显式空」而非继承

写入前会校验枚举值（`rule-preset`、`isp-mode`、`progress-mode`、`s3-bucket-lookup`、`platforms`）、组名合法且不重名、每组 URL 合法、命名块类型已知；与网页保存的主要校验项一致，但禁用且无订阅来源的组在 `subctl` 中放行。任一项失败即中止，不落盘。

改名（`groups.N.name`）会同时断掉订阅端点与默认分享链接；`subctl` 只给出警告，不做分享迁移（那是 WebUI 保存时的行为）。

## 写入磁盘的方式与限制

- 写前先备份为 `config.yaml.bak.<时间戳>`，再以同目录临时文件 + 原子替换落盘，不会留下半截文件。
- **会丢失注释与键序**：`subctl` 用结构体往返序列化，原文件的注释不会保留。介意注释时请改用文本编辑器，或在改动后从备份恢复注释。
- 若原配置含有程序不认识的键，`subctl` 会拒绝保存并指名路径，而不是把它们静默丢掉。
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

修改后的配置由主程序热重载（每 3 秒轮询一次，检测进行中会等到本轮结束）。在 Docker Desktop + Windows 挂载目录下如果迟迟不生效，重启容器一次。
