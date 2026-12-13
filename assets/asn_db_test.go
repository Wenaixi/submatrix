package assets

import (
	"os"
	"path/filepath"
	"testing"
)

// 守护本地 ASN 降级路径的「优雅缺席」：库缺失、路径非法、IP 非法时
// 一律返回 ok=false，绝不 panic、绝不返回 error。
//
// 为什么这条必须测：本地库是运行时下载的可选资源。如果它的缺席会让
// 上层 panic 或阻塞，那「零密钥、可离线」的设计就变成了「没网就崩」。
func TestLookupASNDegradesWhenDBMissing(t *testing.T) {
	// 关闭缓存并指向一个不存在的路径，模拟「从未下载过 ASN 库」。
	CloseASNReader()
	asnOnce.Lock()
	asnPath = filepath.Join(t.TempDir(), "not-exists-Geiger.mmdb")
	asnOnce.Unlock()
	defer func() {
		CloseASNReader()
		asnOnce.Lock()
		asnPath = ""
		asnOnce.Unlock()
	}()

	cases := []string{"8.8.8.8", "2001:4860:4860::8888", "", "not-an-ip", "1.2.3.4.5"}
	for _, ip := range cases {
		asn, org, ok := LookupASN(nil, ip)
		if ok {
			t.Errorf("库缺失时 LookupASN(%q) 不应返回 ok，得到 asn=%d org=%q", ip, asn, org)
		}
	}
}

// 守护非法 IP 直接被挡掉：不该因为一次 ParsedAddr 失败而触碰数据库。
func TestLookupASNRejectsInvalidIP(t *testing.T) {
	for _, ip := range []string{"", "  ", "invalid", "999.1.1.1"} {
		if _, _, ok := LookupASN(nil, ip); ok {
			t.Errorf("非法 IP %q 不应返回 ok", ip)
		}
	}
}

// 守护「库文件损坏」同样只是返回 empty，而不是让进程崩掉。
func TestLookupASNToleratesCorruptDB(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "GeoLite2-ASN.mmdb")
	if err := os.WriteFile(bad, []byte("this-is-not-a-mmdb"), 0o644); err != nil {
		t.Fatalf("准备损坏库失败: %v", err)
	}

	CloseASNReader()
	asnOnce.Lock()
	asnPath = bad
	asnOnce.Unlock()
	defer func() {
		CloseASNReader()
		asnOnce.Lock()
		asnPath = ""
		asnOnce.Unlock()
	}()

	if _, _, ok := LookupASN(nil, "8.8.8.8"); ok {
		t.Fatal("损坏的库不应返回 ok")
	}
}

// 守护 resolveASNPath 与 Country 库同目录（下载逻辑依赖这个布局）。
func TestResolveASNPathSameDirAsCountry(t *testing.T) {
	country, err := resolveDBPath()
	if err != nil {
		t.Skipf("无法解析 Country 库路径（环境不可写）: %v", err)
	}
	asn := resolveASNPath()
	if asn == "" {
		t.Fatal("ASN 库路径不应为空")
	}
	if filepath.Dir(asn) != filepath.Dir(country) {
		t.Errorf("ASN 库应与 Country 库同目录：asn=%q country=%q", asn, country)
	} else if filepath.Base(asn) != "GeoLite2-ASN.mmdb" {
		t.Errorf("ASN 文件名应为 GeoLite2-ASN.mmdb，得到 %q", filepath.Base(asn))
	}
}
