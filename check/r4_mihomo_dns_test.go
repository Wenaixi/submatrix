package check

import (
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/metacubex/mihomo/component/resolver"
)

func mustGlobalConfig(t *testing.T) {
	t.Helper()
	if config.GlobalConfig == nil {
		config.GlobalConfig = &config.Config{}
	}
}

// CHECK-06：SetupMihomoDNS 不得覆盖 SystemResolver。
func TestR4SetupMihomoDNSKeepsSystemResolver(t *testing.T) {
	mustGlobalConfig(t)
	orig := config.GlobalConfig
	t.Cleanup(func() { config.GlobalConfig = orig })
	oldSys, oldDef := resolver.SystemResolver, resolver.DefaultResolver
	t.Cleanup(func() { resolver.SystemResolver, resolver.DefaultResolver = oldSys, oldDef })

	// 调用前置 nil：区分"真设置了 DefaultResolver"与"no-op 保持 init 非 nil"。
	resolver.DefaultResolver = nil

	cfg := *orig
	cfg.NameServer = []string{"not-a-valid-server!!"}
	config.GlobalConfig = &cfg
	SetupMihomoDNS()
	if resolver.SystemResolver != oldSys {
		t.Fatal("自定义 DNS 路径覆盖了 SystemResolver（旧实现红）")
	}
	if resolver.DefaultResolver == nil {
		t.Fatal("自定义 DNS 路径应设置 DefaultResolver（no-op 实现必红）")
	}
	if oldDef != nil && resolver.DefaultResolver == oldDef {
		t.Fatal("DefaultResolver 应为新实例，与旧值相同说明未真设置")
	}

	// 无自定义 DNS：return 不设置，置 nil 后仍应为 nil。
	resolver.DefaultResolver = nil
	cfg2 := *orig
	cfg2.NameServer, cfg2.ProxyServerNameserver = nil, nil
	cfg2.ProxyServerNameserverPolicy = nil
	config.GlobalConfig = &cfg2
	SetupMihomoDNS()
	if resolver.SystemResolver != oldSys {
		t.Fatal("无自定义 DNS 时不应改 SystemResolver")
	}
	if resolver.DefaultResolver != nil {
		t.Fatal("无自定义 DNS 时不应设置 DefaultResolver")
	}
}
