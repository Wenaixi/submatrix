package producer

import (
	"bytes"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

// 行式管道契约（characterization）：固定输入、真实 Produce 与真实单节点编码器对照。
// 当前未知协议（如 wireguard）在 IncludeUnsupportedProxy 打开时不输出、不计数、也不会吐出裸行；
// 未来若为某协议补齐 supported 与编码器分支，必须同步更新本测试的预期。
//
// 测试替换全局 slog.Default，禁止 t.Parallel。
func TestLoonQXLinePipelineContract(t *testing.T) {
	old := slog.Default()
	var logBuf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	ssOK := model.Normalize(map[string]any{
		"name": "ss-normal", "type": "ss", "server": "ss.example.com", "port": 8388,
		"cipher": "aes-128-gcm", "password": "ss-secret",
	})
	vlessWS := model.Normalize(map[string]any{
		"name": "vless-ws", "type": "vless", "server": "vless.example.com", "port": 443,
		"uuid":    "11111111-1111-1111-1111-111111111111",
		"network": "ws", "tls": true, "sni": "vless.example.com",
		"ws-opts": map[string]any{"path": "/vless", "headers": map[string]any{"Host": "vless.example.com"}},
	})
	trojanWS := model.Normalize(map[string]any{
		"name": "trojan-ws", "type": "trojan", "server": "trojan.example.com", "port": 443,
		"password": "trojan-secret", "network": "ws", "tls": true, "sni": "trojan.example.com",
		"ws-opts": map[string]any{"path": "/trojan", "headers": map[string]any{"Host": "trojan.example.com"}},
	})
	anytlsTCP := model.Normalize(map[string]any{
		"name": "anytls-tcp", "type": "anytls", "server": "anytls.example.com", "port": 443,
		"password": "anytls-secret", "network": "tcp", "sni": "anytls.example.com",
	})
	anytlsWS := model.Normalize(map[string]any{
		"name": "anytls-ws-skip", "type": "anytls", "server": "anytls-ws.example.com", "port": 443,
		"password": "anytls-ws-secret", "network": "ws", "ws-opts": map[string]any{"path": "/anytls"},
	})
	vlessReality := model.Normalize(map[string]any{
		"name": "vless-reality-skip", "type": "vless", "server": "reality.example.com", "port": 443,
		"uuid":    "22222222-2222-2222-2222-222222222222",
		"network": "tcp", "tls": true, "security": "reality",
		"reality-opts": map[string]any{"public-key": "reality-public-key", "short-id": "1234"},
	})
	hy2Obfs := model.Normalize(map[string]any{
		"name": "hy2-obfs-skip", "type": "hysteria2", "server": "hy2.example.com", "port": 443,
		"password": "hy2-secret", "obfs": "salamander", "obfs-password": "hy2-obfs-secret",
	})
	ssPortZero := model.Normalize(map[string]any{
		"name": "ss-port-zero-skip", "type": "ss", "server": "ss-zero.example.com", "port": 0,
		"cipher": "aes-128-gcm", "password": "ss-zero-secret",
	})
	unknown := model.Normalize(map[string]any{
		"name": "wireguard-unknown", "type": "wireguard", "server": "wg.example.com", "port": 51820,
	})

	valid := []model.Proxy{ssOK, vlessWS, trojanWS, anytlsTCP}
	skippedNodes := []model.Proxy{anytlsWS, vlessReality, hy2Obfs, ssPortZero}
	// 把跳过与未知节点穿插在合法节点之间，验证它们的位置不改变四个合法节点的相对顺序。
	mixed := []model.Proxy{
		ssOK, anytlsWS, vlessWS, vlessReality, trojanWS, hy2Obfs, anytlsTCP, ssPortZero, unknown,
	}

	targets := []struct {
		name        string
		encode      func(model.Proxy) (string, bool)
		warnMsg     string
		lineHasName func(model.Proxy, string) bool
	}{
		{
			name:    "loon",
			encode:  loonLine,
			warnMsg: "节点无法被 Loon 如实表达，已跳过",
			lineHasName: func(p model.Proxy, line string) bool {
				return strings.HasPrefix(line, p.Name()+" = ")
			},
		},
		{
			name:    "qx",
			encode:  qxLine,
			warnMsg: "节点无法被 Quantumult X 如实表达，已跳过",
			lineHasName: func(p model.Proxy, line string) bool {
				return strings.HasSuffix(line, "tag="+p.Name())
			},
		},
	}

	for _, target := range targets {
		target := target
		t.Run(target.name, func(t *testing.T) {
			produce := func(t *testing.T, ps []model.Proxy, opts Options) ([]byte, []linePipelineWarn) {
				t.Helper()
				logBuf.Reset()
				out, err := Produce(ps, target.name, opts)
				if err != nil {
					t.Fatalf("%s IncludeUnsupportedProxy=%v: Produce 失败: %v", target.name, opts.IncludeUnsupportedProxy, err)
				}
				return out, linePipelineWarns(linePipelineLogRecords(t, logBuf.String()))
			}

			checkOutput := func(t *testing.T, label string, out []byte, wantNodes []model.Proxy) {
				t.Helper()
				if len(out) == 0 {
					t.Errorf("%s: 输出不应为空，期望 %d 行", label, len(wantNodes))
					return
				}
				if !bytes.HasSuffix(out, []byte("\n")) {
					t.Errorf("%s: 输出结尾应恰有一个换行，实际 %q", label, out)
				}
				if bytes.Contains(out, []byte("\n\n")) {
					t.Errorf("%s: 行间/结尾只允许单个换行且不得有空行，实际 %q", label, out)
				}
				lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
				if len(lines) != len(wantNodes) {
					t.Errorf("%s: 期望 %d 行，实际 %d 行：%q", label, len(wantNodes), len(lines), lines)
				}
				for i, line := range lines {
					if strings.TrimSpace(line) == "" {
						t.Errorf("%s: 第 %d 行为空行", label, i+1)
					}
				}
				for i, p := range wantNodes {
					if i >= len(lines) {
						break
					}
					wantLine, ok := target.encode(p)
					if !ok {
						t.Fatalf("%s: 单节点编码器拒绝了可输出节点 %q", label, p.Name())
					}
					wantLine = strings.TrimRight(wantLine, "\n")
					if lines[i] != wantLine {
						t.Errorf("%s: 第 %d 行应来自真实单节点编码器（%s），want %q，got %q", label, i+1, p.Name(), wantLine, lines[i])
					}
					if !target.lineHasName(p, lines[i]) {
						t.Errorf("%s: 第 %d 行名称顺序错误：应属于 %q，got %q", label, i+1, p.Name(), lines[i])
					}
				}
				if got := strings.Count(string(out), "\n"); got != len(wantNodes) {
					t.Errorf("%s: 换行总数应为 %d（每行末尾一个换行，行间恰好一个），实际 %d", label, len(wantNodes), got)
				}
				for _, p := range append(append([]model.Proxy{}, skippedNodes...), unknown) {
					if strings.Contains(string(out), p.Name()) {
						t.Errorf("%s: 不应输出的节点 %q 出现在输出中：%q", label, p.Name(), out)
					}
				}
			}

			var firstMixedOut, firstValidOut, firstEmptyOut []byte
			var firstMixedWarns, firstValidWarns, firstEmptyWarns []linePipelineWarn
			for _, include := range []bool{false, true} {
				opts := Options{IncludeUnsupportedProxy: include}
				label := target.name + " IncludeUnsupportedProxy=" + strconv.FormatBool(include)

				mixedOut, mixedWarns := produce(t, mixed, opts)
				checkOutput(t, label+"/混合批次", mixedOut, valid)
				assertLinePipelineSkipped(t, label+"/混合批次", mixedWarns, target.warnMsg, len(skippedNodes))

				validOut, validWarns := produce(t, valid, opts)
				checkOutput(t, label+"/仅合法节点", validOut, valid)
				assertLinePipelineSkipped(t, label+"/仅合法节点", validWarns, target.warnMsg, 0)
				if !bytes.Equal(mixedOut, validOut) {
					t.Errorf("%s: 跳过节点不得改变可见输出，混合批次与仅合法节点应逐字节一致", label)
				}

				emptyOut, emptyWarns := produce(t, []model.Proxy{}, opts)
				if len(emptyOut) != 0 {
					t.Errorf("%s/空输入: 期望 0 字节，实际 %d 字节：%q", label, len(emptyOut), emptyOut)
				}
				assertLinePipelineSkipped(t, label+"/空输入", emptyWarns, target.warnMsg, 0)

				for _, p := range skippedNodes {
					out, warns := produce(t, []model.Proxy{p}, opts)
					if len(out) != 0 {
						t.Errorf("%s/单节点/%s: 应被跳过，实际输出 %q", label, p.Name(), out)
					}
					assertLinePipelineSkipped(t, label+"/单节点/"+p.Name(), warns, target.warnMsg, 1)
				}
				out, warns := produce(t, []model.Proxy{unknown}, opts)
				if len(out) != 0 {
					t.Errorf("%s/仅未知/%s: 未知协议不应输出，实际 %q", label, unknown.Name(), out)
				}
				assertLinePipelineSkipped(t, label+"/仅未知/"+unknown.Name(), warns, target.warnMsg, 0)

				if !include {
					firstMixedOut, firstMixedWarns = mixedOut, mixedWarns
					firstValidOut, firstValidWarns = validOut, validWarns
					firstEmptyOut, firstEmptyWarns = emptyOut, emptyWarns
					continue
				}
				if !bytes.Equal(firstMixedOut, mixedOut) {
					t.Errorf("%s: IncludeUnsupportedProxy=false/true 的混合批次可见字节应一致（当前未知协议不因打开开关吐出裸行）", label)
				}
				if !reflect.DeepEqual(firstMixedWarns, mixedWarns) {
					t.Errorf("%s: 两态告警数量与文本应一致，false=%+v true=%+v", label, firstMixedWarns, mixedWarns)
				}
				if !bytes.Equal(firstValidOut, validOut) {
					t.Errorf("%s: 两态的仅合法节点可见字节应一致", label)
				}
				if !reflect.DeepEqual(firstValidWarns, validWarns) {
					t.Errorf("%s: 两态的仅合法节点告警应一致，false=%+v true=%+v", label, firstValidWarns, validWarns)
				}
				if !bytes.Equal(firstEmptyOut, emptyOut) {
					t.Errorf("%s: 两态的空输入可见字节应一致", label)
				}
				if !reflect.DeepEqual(firstEmptyWarns, emptyWarns) {
					t.Errorf("%s: 两态的空输入告警应一致，false=%+v true=%+v", label, firstEmptyWarns, emptyWarns)
				}
			}
		})
	}
}

type linePipelineWarn struct {
	Level string
	Msg   string
	Count string
}

func linePipelineWarns(records []map[string]string) []linePipelineWarn {
	var warns []linePipelineWarn
	for _, rec := range records {
		if rec["level"] != "WARN" {
			continue
		}
		warns = append(warns, linePipelineWarn{Level: rec["level"], Msg: rec["msg"], Count: rec["数量"]})
	}
	return warns
}

func assertLinePipelineSkipped(t *testing.T, label string, warns []linePipelineWarn, wantMsg string, want int) {
	t.Helper()
	if want == 0 {
		if len(warns) != 0 {
			t.Errorf("%s: 无 skipped 时不得有汇总 Warn（skipped 应为 0），实际 %d 条：%+v", label, len(warns), warns)
		}
		return
	}
	if len(warns) != 1 {
		t.Fatalf("%s: skipped>0 时应恰好一条汇总 Warn，实际 %d 条：%+v", label, len(warns), warns)
	}
	warn := warns[0]
	if warn.Level != "WARN" {
		t.Errorf("%s: 汇总日志级别应为 WARN，实际 %q", label, warn.Level)
	}
	if warn.Msg != wantMsg {
		t.Errorf("%s: 汇总 Warn 消息不符，want %q，got %q", label, wantMsg, warn.Msg)
	}
	if wantCount := strconv.Itoa(want); warn.Count != wantCount {
		t.Errorf("%s: 汇总 Warn 属性 数量=%q，期望 %d", label, warn.Count, want)
	}
}

// linePipelineLogRecords 解析 slog.TextHandler 的每行 key=value 输出。
// 键（含中文 数量）或值（含空格的 msg）被加引号时先经 strconv.Unquote，避免简单子串误命中。
func linePipelineLogRecords(t *testing.T, raw string) []map[string]string {
	t.Helper()
	var records []map[string]string
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		rec := map[string]string{}
		for _, field := range linePipelineLogFields(line) {
			keyRaw, valRaw, ok := strings.Cut(field, "=")
			if !ok {
				t.Fatalf("无法解析 slog TextHandler 字段 %q（整行 %q）", field, line)
			}
			rec[linePipelineUnquote(t, keyRaw)] = linePipelineUnquote(t, valRaw)
		}
		records = append(records, rec)
	}
	return records
}

// linePipelineLogFields 按空白切分 TextHandler 字段，保留引号内的空格与转义字符。
func linePipelineLogFields(line string) []string {
	var fields []string
	start := -1
	inQuote, escaped := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case escaped:
			escaped = false
		case inQuote && c == '\\':
			escaped = true
		case c == '"':
			inQuote = !inQuote
			if start < 0 {
				start = i
			}
		case c == ' ' && !inQuote:
			if start >= 0 {
				fields = append(fields, line[start:i])
				start = -1
			}
		default:
			if start < 0 {
				start = i
			}
		}
	}
	if start >= 0 {
		fields = append(fields, line[start:])
	}
	return fields
}

func linePipelineUnquote(t *testing.T, s string) string {
	t.Helper()
	if !strings.HasPrefix(s, `"`) {
		return s
	}
	v, err := strconv.Unquote(s)
	if err != nil {
		t.Fatalf("无法反转义 slog 字段 %q: %v", s, err)
	}
	return v
}
