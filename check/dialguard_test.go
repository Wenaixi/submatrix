package check

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
)

func TestIsForbiddenDialTargetTable(t *testing.T) {
	cases := []struct {
		name string
		host string
		want bool
	}{
		{"空", "", true},
		{"回环字面", "127.0.0.1", true},
		{"私网10", "10.0.0.5", true},
		{"私网172", "172.16.0.5", true},
		{"私网192", "192.168.1.5", true},
		{"CGNAT", "100.64.0.5", true},
		{"链路本地元数据", "169.254.169.254", true},
		{"未指定", "0.0.0.0", true},
		{"回环v6字面", "::1", true},
		{"回环v6括号", "[::1]", true},
		{"裸主机名", "localhost", true},
		{"公网字面", "8.8.8.8", false},
		{"DNS解析回环", "localhost.", true},
		{"DNS解析失败放行", "nonexistent.invalid.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isForbiddenDialTarget(tc.host); got != tc.want {
				t.Errorf("isForbiddenDialTarget(%q)=%v，期望 %v", tc.host, got, tc.want)
			}
		})
	}
}

func TestCreateClientDialGuardSwitch(t *testing.T) {
	old := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = old })
	mk := func(server string) map[string]any {
		return map[string]any{"name": "t", "type": "ss", "server": server, "port": 8388, "cipher": "aes-128-gcm", "password": "x"}
	}
	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	if c := CreateClient(mk("127.0.0.1"), 500); c != nil {
		c.Close()
		t.Fatal("开关 false 时 server=127.0.0.1 应被拒（nil）")
	}
	config.GlobalConfig = &config.Config{AllowPrivateTargets: true}
	c := CreateClient(mk("127.0.0.1"), 500)
	if c == nil {
		t.Fatal("开关 true 时 server=127.0.0.1 应放行建客户端")
	}
	c.Close()

	config.GlobalConfig = &config.Config{AllowPrivateTargets: false}
	pc := CreateClient(mk("8.8.8.8"), 500)
	if pc == nil {
		t.Fatal("公网 server 应建客户端成功")
	}
	defer pc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := pc.baseTransport.DialContext(ctx, "tcp", "127.0.0.1:443")
	if err == nil || !strings.Contains(err.Error(), "拒绝连接到本机/内网地址") {
		t.Fatalf("DialContext 层应拒回环，err=%v", err)
	}

	config.GlobalConfig = &config.Config{AllowPrivateTargets: true}
	pc2 := CreateClient(mk("8.8.8.8"), 500)
	if pc2 == nil {
		t.Fatal("公网 server 应建客户端成功（true）")
	}
	defer pc2.Close()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	_, err2 := pc2.baseTransport.DialContext(ctx2, "tcp", "127.0.0.1:443")
	if err2 != nil && strings.Contains(err2.Error(), "拒绝连接到本机/内网地址") {
		t.Fatalf("开关 true 时 DialContext 不应拒回环，err=%v", err2)
	}
}
