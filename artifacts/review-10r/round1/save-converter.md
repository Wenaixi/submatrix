# SAVE 审查（R1 并行，只审不修）

范围：`save/**`、`converter/model`、`converter/parser`、`converter/producer`。对照 CLAUDE.md §26（本地转换内核移植、uint64 解码坑）、§37（save-converter 已修清单与能力矩阵债）、§40（序号回填、分享出口 token）、§41（token 三段打架定版、模板校验）。

## SAVE-01 [P1] save/save.go:562,577-588,1166 — token 剥离正则在引号形态与编码 token 上漏剥，盘上凭据可残留

- 证据：`providerTokenPatternStrict = (?|&)token=[^&"'\s#]*`，`stripProviderTokens` 只做一次 `ReplaceAllString`；§41.4 网关注入已改结构化，但落盘剥离仍是文本正则。
- 可达性：custom 预设/用户自建 output 模板直链写死 token、或 provider url 上游带 `%26token%3D` 编码形态、`token =` 带空格、大小写 `Token=`、引号内以 `#` 提前终止时，正则不匹配或截断不全，盘上 `mihomo.yaml` 残留凭据；§37 已知该文件经 `/group` 下载不注入、经分享出口另剥（出口不在本区），但盘上残留仍会被本地导入与组间自拉路径消费。
- 触发条件：管理员配 custom 模板或 output 同名模板遮蔽 embed（save.go:420-425），模板含上述形态 token。
- 建议修法：落盘后结构化解析 YAML，仅对 `proxy-providers`/`rule-providers` 的 `url` 字段用 `url.Parse`+`Query().Del("token")` 重写，并保留 §41 的网关结构化注入为唯一凭据来源；不要只靠文本正则。
- 置信度：高（正则字面与 §41.4「结构化注入」口径不一致）。

## SAVE-02 [P1] save/save.go:889,901 — history.yaml 保留 sub_url 明文上游订阅 URL，与产物分层承诺冲突

- 证据：`pool = append(pool, sanitizeProxyForYAML(stripInternalState(p)))` 后直接 Marshal 落盘 history.yaml；`stripInternalState`（965）只删 `_state/_state_reason/skipped/raw_name`，不删 `sub_url`/`history_score`；`scoreAndRecycle`（check.go:2501-2505）明示「sub_url/history_score 必须保留，历史池靠它们归属与评分」。
- 可达性：history.yaml 虽不在分享白名单（§24/§37 已加固），但仍是 `/group/<name>/history.yaml` 与组间回灌可达文件；sub_url 含上游机场 token 时，任何能读该文件者即得上游凭据——与 §26「history 含 token 不得分享」的历史结论同源，只是出口收窄而非字段剥离。
- 触发条件：任一轮检测产生非空 historyPool（score>0 节点回收）。
- 建议修法：history 落盘时对 sub_url 做 hostname 归一化或仅保留组内相对引用（`/group/<name>/all.yaml`），或加独立开关默认剥离；评分复用靠指纹而非明文 URL。
- 置信度：高。

## SAVE-03 [P2] save/save.go:725-729,832-842,908-910 — 零可用守卫只保 all/mihomo，多格式与 all-raw 口径分叉导致同目录双版本

- 证据：`skipPrimaryArtifacts := countAlive(results)==0` 时跳过 `writeGroupYAML`（832），但 all-raw/nodes-view/history 仍写（854-902），多格式被 `len(proxiesList)>0` 跳过（908）——即零可用轮次：all-raw 是本轮空/全 skipped 状态，all.yaml/mihomo.yaml 与六格式仍是上一轮可用集。§36.9 已固化此分层判据，§37 又修了 multiformat 零节点删旧文件。
- 可达性：真实可达（网络抖动轮）。当前是有意设计，但运维面无统一「本轮零可用」标记文件，前端 nodes-view 显示 0 alive 而订阅仍分发旧节点，两套矛盾且无日志关联键可查。
- 触发条件：整组瞬时全灭后恢复。
- 建议修法：零可用轮次写一个 `meta.json`/`status` 标记（本轮 alive 数、上轮产物时间），或在 multiformat 分支同步删/标记，保证六格式与 all.yaml 同版本。
- 置信度：中高（设计取舍项，非纯 bug）。

## SAVE-04 [P2] save/save.go:265-276,284-296 — 序号回填键只取占位符左侧基名，index 块不在首段时跨标签误合并且 seq==0 分支不一致

- 证据：`key := left`（266，`strings.Cut(name, placeholder)` 左侧）；§40 已把键从「删占位符后全文」改成「只取左侧」，但当 index 块排在中间/末尾（如 `免费A|mtf<idx>`）时左侧是 `免费A|mtf`，仍与「组名打头」形态基名不同；`stripIndexPlaceholder` seq=="" 分支只 TrimPrefix/TrimSuffix 一个分隔符（291-292），多分隔符同侧残留 `mtf||免费A`。
- 可达性：名称块可配（§39 块系统），用户把 index 排非默认位即可触发；生产默认块顺序（country→countryTag→index→...）左侧恒为国家+角标，country 为空时左侧为空串 → 所有无国家节点共用 key="" 并入同一计数器。
- 触发条件：自定义块序或无国家节点占比高时。
- 建议修法：分组键改为占位符左侧基名 + 右侧非可变标签哈希，或直接用每节点稳定序号（排序后全局递增），并对空基名单列处理；strip 时 `ReplaceAll` 后折叠连续分隔符。
- 置信度：中。

## SAVE-05 [P2] converter/producer/producer.go:259-270,surge.go:131-136,loon.go:132-137,qx.go:121-125 — 能力矩阵分叉：hysteria2 + obfs 在三行式全跳过、sing-box 已支持，§37 债未收口

- 证据：`lineSkipReason` 对 hysteria2 且 `obfs!=""` 一律返回跳过理由（266-268）；surge/loon/qx 的 hysteria2 分支均不输出 obfs/obfs-password；但 sing-box 已在 §37 修为输出 `obfs:{type,password}`（singbox.go:161-167），URI 也输出（uri.go:228-233）。
- 可达性：salamander 混淆 hysteria2 节点在 Surge/Loon/QX/Egern 产物中静默消失（仅一条数量 Warn，multiformat.go:80 还会删旧文件），用户以为节点死了。§37.6「先建客户端×协议×字段能力表」至今无表，四份 producer 各自维护白名单。
- 触发条件：组内全为 obfs-hysteria2 时该平台产物为空被删（404）。
- 建议修法：先立能力矩阵表（协议×平台×字段），producer 只查表；QX/Surge 若官方确无 obfs 字段，应明确「不支持」并在预检里指名，而不是产出时才删文件。
- 置信度：高。

## SAVE-06 [P2] converter/producer/surge.go:138-147,loon.go:139-154,qx.go:127-138 — http/socks5 用户名字段名与位置参数处理不一致，可产非法行

- 证据：surge 用 `typ := p.Type()` 原样（138-140，大小写/别名透传）；loon 位置参数对 user/pass 成对占位（148-153）；qx 用小写常量（128）。三者对同一节点输出不一致。
- 可达性：`type` 为大写或 `socks` 别名时 surge 行类型非法；密码含逗号已被 sanitize，但用户名为空、密码非空时 surge/qx 只追加 password，loon 则补空位——同一节点在两平台一合法一错位。
- 触发条件：http/socks5 节点仅设密码无用户名（真实订阅常见）。
- 建议修法：统一位置参数成对占位口径，并归一 typ 到客户端常量表。
- 置信度：中高。

## SAVE-07 [P2] converter/parser/uri.go:641-667,711-717 — splitHostPort/atoiSafe 无范围校验，端口 0/负数/超界直达 model

- 证据：`splitHostPort` 用 `strconv.Atoi` 后直接返回（648,662），不查 1-65535；parser 侧 `atoiSafe`（711）只是 `strconv.Atoi` 包装，与 model 侧的溢出保护 `atoiSafe`（model/proxy.go:134-155）同名不同实现；`parseVMess` 用 parser 版（283）、`parseSSR` 直用 `strconv.Atoi` 丢弃 err（234）。
- 可达性：parser 生产零引用（§41.1），但经 `converter/script` 上膛链与外部导入预检可达；port=0/65536/负数进 model 后，producer `itoa` 原样输出 0（surge.go:192 注释自认无空串兜底），客户端报文法错而非端口错。
- 触发条件：畸形上游 URI `host:99999`/`host:0`/`host:-1`。
- 建议修法：parser 与 model 收口到同一端口校验（1-65535），err 不得丢弃。
- 置信度：高。

## SAVE-08 [P2] converter/model/proxy.go:96-132 — int() 对 uint64>MaxInt 返回 0、对 float64 静默截断，类型解码仍有静默 0 路径

- 证据：uint64 超界返回 0（119-121）；float32/64 直接 `int(v)`（123-126）截断小数与负数语义丢失；string 走 atoiSafe 溢出返回 0（149-151）。§26.3 已补齐类型分支，但「返回 0」与「字段缺失」不可区分，下游 Port()=0 无法定位是解码失败还是真 0 端口。
- 可达性：goccy 解码大整数、JSON float 端口（`443.0`）均可达；port=0 会让 Normalize 拼出 `host:0` 当名字（31）。
- 触发条件：上游端口写成浮点或超大整数。
- 建议修法：int() 增加 (value, ok) 或在 Normalize 层对 port 做范围校验并打 Warn 指名节点。
- 置信度：中高。

## SAVE-09 [P2] converter/parser/clashyaml.go:15-21,29-51 — YAML 别名/深度无上限直通 Unmarshal，与 proxy 侧别名炸弹防护不对齐

- 证据：`yaml.Unmarshal([]byte(input), &doc)` 无尺寸/别名预检；§36/§37 已记录 goccy 别名横向膨胀深度限制无效（proxy/parse 已加 `hasYamlAlias` 守卫），本包无同等守卫。
- 可达性：parser 生产零引用（§41.1），经预检/脚本上膛链可达时，KB 级别名文件可展开至 GB 级 map。
- 触发条件：恶意/畸形 Clash YAML 含锚点别名。
- 建议修法：与 proxy/parse 共用别名检测与流式上限，命中即走逐节点解析或拒绝。
- 置信度：中（不可达性压低一级）。

## SAVE-10 [P2] save/save.go:54,89,102-118 — 模板拉取 IsLocalURL 保守返回 true 时走本地读，public-url 公网域名误判成本地文件名

- 证据：`if utils.IsLocalURL(source)`（89）为真即 `readLocalMihomoTemplate` 按 `path.Base(u.Path)` 取文件名读 output（107-118）；§36.3 已记 IsLocalURL 在 DNS 失败时保守 true 的坑，本处仍在用它做分支判据（与 §41「纯文本判定」口径不一致）。
- 可达性：`mihomo-overwrite-url` 填公网模板且无 DNS 时，误走本地分支读不到文件 → 返回错误 → 上层走 fetchAny 重试或降级裸节点，模板选择不确定。
- 触发条件：custom 预设 + 公网 overwrite URL + DNS 不可用。
- 建议修法：改纯文本回环判定（localhost/127.0.0.1/::1+监听端口），与拉取侧 §36 口径一致。
- 置信度：中高。

## SAVE-11 [P3] save/method/local.go:99-114,stats.go:97-112 — validateInput 只查 Base==filename，Windows 盘符/保留名/尾随点空格未拦

- 证据：两处相同实现，`filepath.Base(filename)!=filename` 只拦分隔符；`C:foo`、`CON`、`foo.`、`foo ` 在 Windows 上语义异常。
- 可达性：Save/SaveToStats 的 filename 来自内部固定名（stats/subs-analysis.yaml 等），外部可控面小，故 P3。
- 触发条件：未来新调用方传入用户可控文件名。
- 建议修法：复用 save.go 的 windowsReservedNames 集合统一校验。
- 置信度：中。

## SAVE-12 [P3] save/save.go:304-350 — sanitizeProxyForYAML 只处理 map[string]any/[]any/[]byte，map[any]any 与嵌套结构体直通 Marshal 可能失败

- 证据：`sanitizeYAMLValue` switch 只含三型（329-346），其余原样返回；parser 已有 toStringMap 深转（clashyaml.go:111-138），但 save 侧 historyPool 来自 check 层原始 map，含 `map[any]any` 时 Marshal 行为未定义/报错被吞为 Error 日志（898-899）。
- 可达性：goccy 解码通常产 map[string]any，可达性低。
- 触发条件：历史文件回读+新字段组合。
- 建议修法：补 map[any]any 分支或统一走 toStringMap。
- 置信度：中。

## SAVE-13 [P3] converter/producer/uri.go:75,126-156,199,218,234,247-249 — URI 输出 host/port/uuid 未做结构字符转义，server 含 @/#/: 时产出歧义 URI

- 证据：多处 `fmt.Sprintf("...@%s:%d?...", p.Server(), p.Port())` 原样拼接 server；仅 name/password/uuid 做了 PathEscape，server 未转义。trojan password 已转义、uuid（vless 199）未转义。
- 可达性：server 来自上游字段，含 `::1` 裸 IPv6 不加方括号、含 `@` 时自家 parser 按 LastIndex 切分错位（uri.go:330）。
- 触发条件：IPv6 节点或畸形 server。
- 建议修法：server 用 `net.JoinHostPort` 统一拼装，§37 能力矩阵表一并收口。
- 置信度：中。

## SAVE-14 [P3] converter/producer/singbox.go:46-50,221-234 — DeleteUnderscoreFields 与 Internal 组合语义反直觉，producer 内外口径不一致

- 证据：`if !opts.Internal || opts.DeleteUnderscoreFields` 才删 _ 字段（46）；mihomo.go:56、produceJSON:71 同写法。即 Internal=true 且 Delete=false 时保留 _ 字段——multiformat 传 Delete=true（multiformat.go:61）故安全，但直调 Produce 的新调用方易误传。
- 可达性：当前唯一生产调用 multiformat 已正确传参；潜伏。
- 建议修法：Options 改显式枚举或在注释中点名组合不可达，考虑把 multiformat 的传参固化为常量。
- 置信度：中。

## 已核实无问题（避免重复上报）

- 行式注入：sanitizeLineName/Value 已覆盖换行/逗号/=/%/tab（producer.go:136-189），FIX 引用 §36 C-15、§37 surge obfs/reality 已落地，本文不再重复。
- 模板渲染：占位符残留（save.go:535-540）、空直链 fail-fast（532-534）、引用完整性（render_validate.go:46-134）、未知 preset 报错（387）均已落地，§41 落地记录与代码一致。
- 组名路径穿越：validGroupName 双重校验（654-673）+入口正则，save 侧已闭环。
- 序号主路径：§40 三修复（左侧基名、角标相邻、跨标签连续）代码在位，SAVE-04 仅边界残留。
