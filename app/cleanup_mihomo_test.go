package app

import (
	"testing"

	"github.com/Wenaixi/submatrix/check"
	"github.com/Wenaixi/submatrix/config"
	"github.com/metacubex/mihomo/component/resolver"
)

// check-core-4：SetupMihomoDNS 会按自定义 DNS 注入节点专属解析器
// （resolver.ProxyServerHostResolver），cleanupMihomo 必须与 DefaultResolver
// 成对清理并置 nil，否则热重载后旧实例（含 policy 规则）持续驻留。
func TestCleanupMihomoClearsProxyServerHostResolver(t *testing.T) {
	if config.Current() == nil {
		config.Store(&config.Config{})
	}
	orig := config.Current()
	t.Cleanup(func() { config.Store(orig) })
	oldProxy, oldDef := resolver.ProxyServerHostResolver, resolver.DefaultResolver
	t.Cleanup(func() {
		resolver.ProxyServerHostResolver = oldProxy
		resolver.DefaultResolver = oldDef
	})

	cfg := *orig
	cfg.NameServer = []string{"223.5.5.5"}
	cfg.ProxyServerNameserver = []string{"1.1.1.1"}
	config.Store(&cfg)
	resolver.DefaultResolver = nil
	resolver.ProxyServerHostResolver = nil

	check.SetupMihomoDNS()
	if resolver.ProxyServerHostResolver == nil {
		t.Fatal("前置条件：自定义 DNS 应注入 ProxyServerHostResolver")
	}

	cleanupMihomo()
	if resolver.ProxyServerHostResolver != nil {
		t.Fatal("cleanupMihomo 后 ProxyServerHostResolver 应为 nil")
	}
	if resolver.DefaultResolver != nil {
		t.Fatal("cleanupMihomo 后 DefaultResolver 应为 nil")
	}
}
