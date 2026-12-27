# 规则模板与预设

本页说明 `mihomo.yaml` 里的分流规则从哪里来、八种预设各加载什么、如何覆盖，以及出错时会发生什么。

## 预设从哪选

组配置的 `rule-preset` 决定模板，默认 `mrs`：

| 预设 | 加载的模板 | 说明 |
| --- | --- | --- |
| `pro_full` | `Mihomo-Rules-126.yaml` | 完整模板，126 策略组，含流媒体与 AI 分流 |
| `pro_lite` | `Mihomo-Rules-Lite-CDN.yaml` | 精简策略组 |
| `acl4ssr` | `ACL4SSR_Online_Full.yaml` | 经典 ACL4SSR 在线全量规则集（旧默认，见下方注意） |
| `direct_pure` | 无 | 纯节点直通，不注入任何策略组 |
| `custom` | `overwrite-url` 指定的模板；未填则 `Mihomo-Rules-CDN.yaml` | 自定义模板 |
| `mrs` | `Mihomo-Base.yaml` 骨架 + `RulePack-MRS.yaml` | **默认**。MetaCubeX 官方 MRS 规则包，加载最快 |
| `sukka` | 骨架 + `RulePack-Sukka.yaml` | SukkA 规则集，仅 text 格式 |
| `minimal` | 骨架 + `RulePack-Minimal.yaml` | 零第三方依赖，只用内置 GEOIP/GEOSITE |

取值大小写与首尾空白不敏感，空值回落默认。保存配置时写入未知预设会直接返回 400，并列出上面八个合法值；运行期不会再静默落回 126 模板。

## 三套自组装预设的共同行为

`mrs` / `sukka` / `minimal` 共用同一份 `Mihomo-Base.yaml` 骨架，只替换规则段，因此三者行为一致的部分如下：

**AI 专项排在通用 google 与直连之前。** 顺序是 `ai-providers` → `google-gemini` → `openai` → 通用 `google` → 直连 `cn`。这条顺序是修 AI Studio 的关键：
`acl4ssr` 把 `GoogleCN`（直连清单）排在 AI 规则之前，而该清单含 `www.gstatic.com`、`fonts.gstatic.com`、`update.googleapis.com`，
于是 AI Studio 的静态资源与接口被提前直连，表现为「页面框架出来了、内容加载不全」。自组装预设把 AI 专项抢在前面，并用 `google-gemini`
覆盖 `aistudio.google.com`、`antigravity.google`、`antigravity*.googleapis.com`、`cloudcode-pa.googleapis.com`。

**GitHub 与 Steam 是独立品牌组。** 它们不再被「代码托管」「游戏」「微软」等中文合并组收走。骨架的 `GitHub` 组默认给 `节点选择` 与 `DIRECT`，
`Steam` 组默认 `DIRECT` 优先（商店与下载在国内直连通常更快，社区与创意工坊再手动切代理）。

`mrs` / `sukka` / `minimal` 走「骨架 + 规则包」：骨架不含 `proxy-providers`，节点以 `proxies` 内联写入，策略组用 `include-all` 匹配，产物里不会出现带凭据的远端直链。其余预设是整份模板，通过 `{{ProviderURL}}` 占位符引用本组节点。

## 模板来源的优先级

同一份模板可能来自多个位置，取用顺序如下：

1. 全局 `mihomo-overwrite-url`（若配置且可拉取）；
2. `output/` 下的同名模板文件（会遮蔽内置版本，日志会给出警告）；
3. 程序内嵌的 `assets/` 模板（容器镜像里也一定有）；
4. 以上都失败时的 HTTP 自拉兜底。

把 `assets/` 下的模板复制到 `output/` 即可本地定制，下次检测自动生效，无需重启。清单见 [保存方法配置](Storage) 与仓库 `assets/` 目录。

## 占位符与凭据

- 整份模板里的 `{{ProviderURL}}` 会被替换为本组产物的直链。
- 替换后若仍残留任何 `{{...}}`，本次 `mihomo.yaml` 会降级为本轮的纯节点列表（与新的 `all.yaml` 同代），日志给出错误；上一版保留为 `mihomo.yaml.prev`。
- 模板含 `{{ProviderURL}}` 而 `public-url` 不合规（或无法推导出可用地址）时，渲染直接失败，不会写出半截配置。
- 落盘的 `mihomo.yaml` **不含订阅凭据**：写盘后会剥离 provider 直链里的 token。客户端下载时，网关按当前 `subscription-key` 重新注入，并按请求域名自适应。因此 `mihomo.yaml` 可以安全地经分享码分发。

## 覆盖：rule-overrides

组配置的 `rule-overrides`（WebUI 抽屉「分流模板」分区）可以微调预设：

```yaml
rule-overrides:
  providers:
    google:            # provider 名；只合并写出的字段
      interval: 3600
  rules:               # 非空时整段替换预设 rules
    - DOMAIN-SUFFIX,example.com,DIRECT
    - MATCH,节点选择
```

- `providers` 按名浅合并，只允许 `type` / `behavior` / `format` / `url` / `interval` / `proxy` / `path` / `header` 字段；未知字段在装配期报错，不会静默写进产物。
- `rules` 非空即整段替换预设的 `rules`。

## 落盘前的校验

模板合并后、写盘前会做一次结构校验，失败时：

- `mihomo.yaml` 降级为本轮的纯节点列表（与新的 `all.yaml` 同代），日志报错；
- 上一版 `mihomo.yaml` 保留为 `mihomo.yaml.prev`（再上一版为 `.prev2`）。

刻意不保留旧 `mihomo.yaml`：它属于上一代产物，与新写出的 `all.yaml` 混用会出现
策略组引用旧节点、provider 直链跨代的矛盾。要么同代，要么留备份，不做跨代拼接。

校验项包括：占位符残留、`RULE-SET` 引用了不存在的 rule-provider、策略组引用不存在的 provider 或节点、`MATCH` / `RULE-SET` 的目标组不存在。错误信息会指名具体条目。

## 备份

每次写组文件前会把上一版留为 `mihomo.yaml.prev`，再上一版为 `.prev2`（最近两版）。这是产物备份，与配置文件的 `.bak` 是两套语义。

## 自定义模板

1. 组配置 `rule-preset: custom`；
2. 在 `overwrite-url` 填模板地址（只接受 `http://` / `https://`）。

也可以不填 `overwrite-url`，此时使用内置的 `Mihomo-Rules-CDN.yaml`。模板写好后建议先在抽屉里用「测试导入」预检，渲染错误会直接显示，不必等整轮检测。

## 无头修改

```bash
subctl set groups.0.rule-preset mrs
subctl presets
```

`presets` 会列出八个预设与每组当前生效的预设。详见 [subctl 无头运维](subctl)。
