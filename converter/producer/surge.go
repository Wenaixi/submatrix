package producer

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/Wenaixi/submatrix/converter/model"
)

// produceSurge 输出 Surge 配置。
//
// Surge 的节点是行式格式，每行形如：
//
//	名称 = 类型, host, port, key=value, key=value
//
// 与 Clash 体系的差别主要在字段名映射（cipher -> encrypt-method 等）。
//
// 产物只是 [Proxy] 段可用的「策略行片段」，不是完整 profile：
// 可放进外部文件并通过 policy-path 引用，或手工粘贴进 [Proxy] 段；
// 它不含 [General] / [Rule] / [Proxy Group] 等其余段落，不能直接当整份配置使用。
func produceSurge(ps []model.Proxy, opts Options) ([]byte, error) {
	// supported 必须严格等于 surgeLine 里真正实现的分支集合。
	//
	// 此前这里列了 11 种（含 snell/tuic/wireguard/anytls），但 surgeLine 的 switch
	// 没有对应 case，那些协议会走到 default 返回 false，被下面 continue 静默丢弃，
	// 且不产生任何日志。白名单比实现宽 = 调用方以为支持、实际丢节点、无从排查。
	// 要新增协议时，先写 surgeLine 的 case，再往这里加名字，两侧必须同步。
	supported := map[string]bool{
		"ss": true, "vmess": true, "trojan": true, "http": true,
		"socks5": true, "vless": true, "hysteria2": true,
	}

	var b strings.Builder
	skippedUnsupported := 0
	skippedUnrepresentable := 0
	skippedBuildFailed := 0
	for _, p := range ps {
		t := strings.ToLower(p.Type())
		if !opts.IncludeUnsupportedProxy && !supported[t] {
			skippedUnsupported++
			continue
		}
		// REALITY / 无法表达的 ss 混淆 / hysteria2 混淆：整条跳过，不写降级行。
		if reason := lineSkipReason(p); reason != "" {
			skippedUnrepresentable++
			slog.Warn("Surge 跳过节点", "名称", p.Name(), "类型", t, "原因", reason)
			continue
		}
		line, ok := surgeLine(p)
		if !ok {
			skippedBuildFailed++
			slog.Warn("Surge 无法生成节点行", "名称", p.Name(), "类型", t)
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	skipped := skippedUnsupported + skippedUnrepresentable + skippedBuildFailed
	if skipped > 0 {
		slog.Warn("节点无法被 Surge 如实表达，已跳过",
			"数量", skipped,
			"unsupported", skippedUnsupported,
			"unrepresentable", skippedUnrepresentable,
			"build_failed", skippedBuildFailed,
		)
	}
	return []byte(b.String()), nil
}

// surgeLine 把单个节点转成 Surge 的一行配置。
func surgeLine(p model.Proxy) (string, bool) {
	name := p.Name()
	if name == "" {
		name = fmt.Sprintf("%s:%d", sanitizeLineValue(normalizedServer(p)), p.Port())
	}
	// 【安全修复 2026-11-30】节点名参与行式格式，必须清理。
	// 名称含换行会凭空注入整条伪造代理行；含 = 会让自家 parser 在第一个 = 处切断。
	name = sanitizeLineName(name)

	switch strings.ToLower(p.Type()) {
	case "ss":
		parts := []string{
			"ss", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()),
			"encrypt-method=" + sanitizeLineValue(cipherOf(p)),
			"password=" + sanitizeLineValue(p.GetString("password")),
		}
		obfs, _ := parseSSObfs(p)
		parts = append(parts, ssObfsParams(obfs)...)
		parts = appendCommonSurge(parts, p)
		return name + " = " + strings.Join(parts, ", "), true

	case "trojan":
		parts := []string{"trojan", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), "password=" + sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sanitizeLineValue(sni))
		}
		parts = appendSurgeSkipCertVerify(parts, p)
		return name + " = " + strings.Join(parts, ", "), true

	case "vmess":
		parts := []string{
			"vmess", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()),
			"username=" + sanitizeLineValue(p.GetString("uuid")),
		}
		if p.Get("tls") == true {
			parts = append(parts, "tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "sni="+sanitizeLineValue(sni))
			}
		}
		if networkLower(p) == "ws" {
			parts = append(parts, "ws=true")
			if path := pathOf(p); path != "" {
				parts = append(parts, "ws-path="+sanitizeLineValue(path))
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "ws-headers=Host:"+sanitizeLineValue(host))
			}
		}
		if p.Get("tls") == true {
			parts = appendSurgeSkipCertVerify(parts, p)
		}
		parts = appendSurgeTFO(parts, p)
		return name + " = " + strings.Join(parts, ", "), true

	case "vless":
		parts := []string{"vless", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), "username=" + sanitizeLineValue(p.GetString("uuid"))}
		if p.Get("tls") == true {
			parts = append(parts, "tls=true")
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "sni="+sanitizeLineValue(sni))
			}
		}
		if flow := p.GetString("flow"); flow != "" {
			parts = append(parts, "flow="+sanitizeLineValue(flow))
		}
		if networkLower(p) == "ws" {
			parts = append(parts, "ws=true")
			if path := pathOf(p); path != "" {
				parts = append(parts, "ws-path="+sanitizeLineValue(path))
			}
			if host := hostOf(p); host != "" {
				parts = append(parts, "ws-headers=Host:"+sanitizeLineValue(host))
			}
		}
		if p.Get("tls") == true {
			parts = appendSurgeSkipCertVerify(parts, p)
		}
		parts = appendSurgeTFO(parts, p)
		return name + " = " + strings.Join(parts, ", "), true

	case "hysteria2":
		parts := []string{"hysteria2", sanitizeLineValue(normalizedServer(p)), itoa(p.Port()), "password=" + sanitizeLineValue(p.GetString("password"))}
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sanitizeLineValue(sni))
		}
		parts = appendSurgeSkipCertVerify(parts, p)
		return name + " = " + strings.Join(parts, ", "), true

	case "http", "socks5":
		typ := p.Type()
		// Surge 用类型名承载 TLS：http 走 https，socks5 走 socks5-tls。
		// 此前只写明文类型，TLS/SNI/证书校验一并丢失，客户端按明文
		// 连接 TLS 端口必然失败（Loon / QX / Egern 的同类分支都已处理）。
		if p.Get("tls") == true {
			if strings.EqualFold(typ, "http") {
				typ = "https"
			} else {
				typ = "socks5-tls"
			}
		}
		parts := []string{typ, sanitizeLineValue(normalizedServer(p)), itoa(p.Port())}
		if user := p.GetString("username"); user != "" {
			parts = append(parts, "username="+sanitizeLineValue(user))
		}
		if pass := p.GetString("password"); pass != "" {
			parts = append(parts, "password="+sanitizeLineValue(pass))
		}
		if p.Get("tls") == true {
			if sni := sniOf(p); sni != "" {
				parts = append(parts, "sni="+sanitizeLineValue(sni))
			}
			parts = appendSurgeSkipCertVerify(parts, p)
		}
		return name + " = " + strings.Join(parts, ", "), true

	default:
		return "", false
	}
}

func appendCommonSurge(parts []string, p model.Proxy) []string {
	if p.Get("udp") == true {
		parts = append(parts, "udp-relay=true")
	}
	if p.Get("tfo") == true {
		parts = append(parts, "tfo=true")
	}
	if p.Get("tls") == true {
		if sni := sniOf(p); sni != "" {
			parts = append(parts, "sni="+sanitizeLineValue(sni))
		}
	}
	parts = appendSurgeSkipCertVerify(parts, p)
	return parts
}

// appendSurgeTFO 按官方 surge.js 的取键顺序追加 TCP Fast Open：tfo 优先，缺省才看
// fast-open 别名；只有显式 true 才输出。vmess/vless 的 UDP 由协议本身承载，
// 不能用 appendCommonSurge（它会写 udp-relay 和重复 sni）。
func appendSurgeTFO(parts []string, p model.Proxy) []string {
	v := p.Get("tfo")
	if v == nil {
		v = p.Get("fast-open")
	}
	if v == true {
		parts = append(parts, "tfo=true")
	}
	return parts
}

// appendSurgeSkipCertVerify 追加证书校验开关。
// 与 URI 产物的 insecureTrue 同口径：只采信显式布尔 true，
// 不认字符串 "true" / 1，避免把机场填写的 "false" 误判成真。
func appendSurgeSkipCertVerify(parts []string, p model.Proxy) []string {
	if p.Get("skip-cert-verify") == true {
		parts = append(parts, "skip-cert-verify=true")
	}
	return parts
}

func cipherOf(p model.Proxy) string {
	if c := p.GetString("cipher"); c != "" {
		return c
	}
	return p.GetString("method")
}

func sniOf(p model.Proxy) string {
	if s := p.GetString("sni"); s != "" {
		return s
	}
	return p.GetString("servername")
}

// itoa 把端口转成字符串。
//
// 不能对 0 返回空串：行式格式里端口是位置参数（类型, 主机, 端口, ...），
// 空串会产出 `ss, host, , encrypt-method=...` 这种「两个逗号夹空值」的行，
// 客户端解析直接失败，且错误信息指向整行而不是端口。返回 "0" 至少让语法完整，
// 客户端能报出「端口不合法」这种可定位的错误。
func itoa(n int) string {
	return fmt.Sprint(n)
}
