package app

// APPWEB-7：词法判界（Join + Rel）只看字面路径，Stat/ReadFile/c.File
// 却会跟随符号链接。这里锁定真实路径判界，并做一次出口级验证。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestResolveUnderDirRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	outside := t.TempDir()

	okFile := filepath.Join(base, "ok.yaml")
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := resolveUnderDir(base, okFile); !ok || got == "" {
		t.Fatalf("正常文件应通过，实际 ok=%v path=%q", ok, got)
	}

	secret := filepath.Join(outside, "secret.yaml")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link.yaml")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("当前平台/权限不允许创建符号链接: %v", err)
	}
	if got, ok := resolveUnderDir(base, link); ok {
		t.Fatalf("指向目录外的软链必须拒绝，实际放行到 %q", got)
	}

	// 目录本身是软链：base/linkdir -> outside，穿过它同样必须拒绝。
	linkDir := filepath.Join(base, "linkdir")
	if err := os.Symlink(outside, linkDir); err != nil {
		t.Skipf("当前平台/权限不允许创建目录符号链接: %v", err)
	}
	if got, ok := resolveUnderDir(base, filepath.Join(linkDir, "secret.yaml")); ok {
		t.Fatalf("穿过软链目录也必须拒绝，实际放行到 %q", got)
	}
}

// 出口级验证：/more 是匿名入口，软链必须被同一条判据拒绝。
func TestPublicShareRejectsSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.yaml")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "leak.yaml")); err != nil {
		t.Skipf("当前平台/权限不允许创建符号链接: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := &App{}
	r.GET(PublicPath+"/*filepath", app.handleFileShare(dir, false))

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/more/leak.yaml", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("软链指向目录外必须 403，实际 %d（内容: %s）", w.Code, w.Body.String())
	}
}
