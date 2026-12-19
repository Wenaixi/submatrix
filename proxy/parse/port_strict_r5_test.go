package parse

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

// R5-06：端口统一走 utils.ParsePort。443.5 这类小数必须整节点丢弃并计失败，
// 不得被 ToIntPort 截断成 443 后当成合法端口放行。
func TestR5SingBoxOutboundFractionalPortRejected(t *testing.T) {
	fc := NewFailCounter()
	got := ConvertSingBoxOutboundsWithCounter([]any{
		map[string]any{"type": "vmess", "tag": "bad", "server": "1.2.3.4", "server_port": 443.5, "uuid": "u"},
	}, fc)
	if len(got) != 0 {
		t.Fatalf("443.5 不得截断为 443 后放行，得到 %v", got)
	}
	if fc.Load() != 1 {
		t.Fatalf("被拒节点应计入 fc，得到 %d", fc.Load())
	}

	// 正向：合法端口照常放行。
	ok := ConvertSingBoxOutboundsWithCounter([]any{
		map[string]any{"type": "vmess", "tag": "good", "server": "1.2.3.4", "server_port": 443, "uuid": "u"},
	}, NewFailCounter())
	if len(ok) != 1 || ok[0]["port"] != 443 {
		t.Fatalf("合法端口应保留为 int，得到 %v", ok)
	}
}

func TestR5WireGuardURIPortRejected(t *testing.T) {
	for _, link := range []string{
		"wireguard://k@1.2.3.4:0?publickey=p",
		"wireguard://k@1.2.3.4:99999?publickey=p",
	} {
		if n := ParseWireGuardURI(link); n != nil {
			t.Errorf("非法端口必须整节点丢弃 %q，得到 %v", link, n)
		}
	}
	n := ParseWireGuardURI("wireguard://k@1.2.3.4:51820?publickey=p")
	if n == nil || n["port"] != 51820 {
		t.Fatalf("合法端口应保留，得到 %v", n)
	}
}

func TestR5SSRURIFractionalPortRejected(t *testing.T) {
	// 格式: host:port:protocol:method:obfs:password_base64
	raw := "1.2.3.4:443.5:origin:aes-256-cfb:plain:cHc="
	link := "ssr://" + base64.StdEncoding.EncodeToString([]byte(raw))
	if n := ParseSSRURI(link); n != nil {
		t.Fatalf("443.5 不得截断为 443，得到 %v", n)
	}

	good := "ssr://" + base64.StdEncoding.EncodeToString([]byte("1.2.3.4:8388:origin:aes-256-cfb:plain:cHc="))
	if n := ParseSSRURI(good); n == nil || n["port"] != 8388 {
		t.Fatalf("合法端口应保留，得到 %v", n)
	}
}

func TestR5GeneralJSONArrayFractionalServerPortRejected(t *testing.T) {
	fc := NewFailCounter()
	got := ConvertGeneralJSONArrayWithCounter([]any{
		map[string]any{"server": "1.2.3.4", "server_port": 443.5, "method": "aes-256-gcm", "password": "p"},
	}, fc)
	if len(got) != 0 {
		t.Fatalf("443.5 不得截断为 443 后放行，得到 %v", got)
	}
	if fc.Load() != 1 {
		t.Fatalf("被拒节点应计入 fc，得到 %d", fc.Load())
	}

	ok := ConvertGeneralJSONArrayWithCounter([]any{
		map[string]any{"server": "1.2.3.4", "server_port": 8388, "method": "aes-256-gcm", "password": "p"},
	}, NewFailCounter())
	if len(ok) != 1 || ok[0]["port"] != 8388 {
		t.Fatalf("合法端口应保留，得到 %v", ok)
	}
}

func TestR5V2RayJSONLinesFractionalPortRejected(t *testing.T) {
	line := []byte(`{"protocol":"vmess","settings":{"vnext":[{"address":"1.2.3.4","port":443.5,"users":[{"id":"u"}]}]}}`)
	fc := NewFailCounter()
	if got := ParseV2RayJSONLinesWithCounter(line, fc); len(got) != 0 {
		t.Fatalf("443.5 不得截断为 443 后放行，得到 %v", got)
	}
	if fc.Load() != 1 {
		t.Fatalf("被拒节点应计入 fc，得到 %d", fc.Load())
	}

	good := []byte(`{"protocol":"vmess","settings":{"vnext":[{"address":"1.2.3.4","port":443,"users":[{"id":"u"}]}]}}`)
	ok := ParseV2RayJSONLinesWithCounter(good, NewFailCounter())
	if len(ok) != 1 || ok[0]["port"] != 443 {
		t.Fatalf("合法端口应保留，得到 %v", ok)
	}
}

func TestR5BracketKVFractionalPortRejected(t *testing.T) {
	fc := NewFailCounter()
	got := ParseBracketKVProxiesWithCounter([]byte("NodeA = ss, 1.2.3.4, 443.5, cipher=aes-256-gcm, password=p\n"), fc)
	if len(got) != 0 {
		t.Fatalf("443.5 不得截断为 443 后放行，得到 %v", got)
	}
	if fc.Load() != 1 {
		t.Fatalf("被拒节点应计入 fc，得到 %d", fc.Load())
	}

	ok := ParseBracketKVProxiesWithCounter([]byte("NodeB = ss, 1.2.3.4, 8388, cipher=aes-256-gcm, password=p\n"), NewFailCounter())
	if len(ok) != 1 || ok[0]["port"] != 8388 {
		t.Fatalf("合法端口应保留，得到 %v", ok)
	}
}

// R5-06b：ToIntPort 的 json.Number 分支与 int64 分支同判据，超平台 int 范围返回 0。
func TestR5ToIntPortJSONNumberNarrow(t *testing.T) {
	if got := ToIntPort(json.Number("8388")); got != 8388 {
		t.Fatalf("合法 json.Number 应转换，得到 %d", got)
	}
	if got := ToIntPort(json.Number("443.5")); got != 0 {
		t.Fatalf("非整数 json.Number 应返回 0，得到 %d", got)
	}
}
