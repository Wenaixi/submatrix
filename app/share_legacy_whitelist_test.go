package app

// APPWEB-9：/sub（凭全局分享密码）与 /more（匿名）两个历史目录
// 此前只做路径穿越校验，目录内任意文件都能下载。这里锁定白名单，
// 并保证列表页与文件下发使用同一判据。

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

func TestLegacyShareDirectoriesRestrictFiles(t *testing.T) {
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SharePassword: "test-share-password"}

	dir := t.TempDir()
	for name, content := range map[string]string{
		"all.yaml":     "proxies: []\n",
		"history.yaml": "proxies: []\n",
		"evil.zip":     "PK\x03\x04",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := &App{}
	r.GET(SubPath+"/:code/*filepath", app.handleEncryptedShare(dir))
	r.GET(PublicPath+"/*filepath", app.handleFileShare(dir, false))

	cookie := &http.Cookie{Name: subShareCookieName, Value: subShareCookieValue("test-share-password")}
	get := func(path string, withCookie bool) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if withCookie {
			req.AddCookie(cookie)
		}
		r.ServeHTTP(w, req)
		return w.Code
	}

	// /sub：凭有效分享 Cookie 也只能拿到白名单文件。
	// catch-all 路由要求尾部斜杠（浏览器会被 gin 301 到该形态）。
	if code := get("/sub/all.yaml/", true); code != http.StatusOK {
		t.Fatalf("all.yaml 应可下载，实际 %d", code)
	}
	if code := get("/sub/history.yaml/", true); code != http.StatusForbidden {
		t.Fatalf("history.yaml 含上游订阅 URL，必须拒绝，实际 %d", code)
	}
	if code := get("/sub/evil.zip/", true); code != http.StatusForbidden {
		t.Fatalf("非白名单文件必须拒绝，实际 %d", code)
	}

	// /more：匿名目录只放行订阅文本类扩展名。
	if code := get("/more/all.yaml", false); code != http.StatusOK {
		t.Fatalf("/more/all.yaml 应可下载，实际 %d", code)
	}
	if code := get("/more/evil.zip", false); code != http.StatusForbidden {
		t.Fatalf("/more 非文本类文件必须拒绝，实际 %d", code)
	}

	// 列表页过滤与下发同一判据：展示出来的每一项都必须点得动。
	files := filterDirFiles([]FileEntry{
		{Name: "all.yaml"}, {Name: "history.yaml"}, {Name: "evil.zip"},
	}, legacySubFileAllowed)
	if len(files) != 1 || files[0].Name != "all.yaml" {
		t.Fatalf("列表页应只保留白名单文件，实际 %+v", files)
	}
}
