package assets

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// 对应 glue-17：在线更新必须「先下到临时文件、校验通过再原子替换」。
// 旧实现先把线上库改名成 .bak 再直接下载到正式路径，
// 下载窗口内被杀就留下截断文件，而 OpenMaxMindDB 只要文件存在就跳过解压。
func TestInstallMMDBKeepsOldFileWhenDownloadTruncated(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "GeoLite2-Country.mmdb")
	if err := os.WriteFile(dbPath, []byte("OLD-DB"), 0o644); err != nil {
		t.Fatalf("准备旧库失败: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 声明 4096 字节，只给 5 字节：模拟下载中途断开
		w.Header().Set("Content-Length", "4096")
		_, _ = w.Write([]byte("short"))
	}))
	defer srv.Close()

	if err := installMMDBDownload(srv.URL, dbPath); err == nil {
		t.Fatal("截断的下载必须判定失败")
	}

	got, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("线上库被下载流程破坏: %v", err)
	}
	if string(got) != "OLD-DB" {
		t.Fatalf("线上库被覆盖，内容变成 %q", string(got))
	}
	if _, err := os.Stat(dbPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("失败后残留临时文件，下次启动会误判为可用")
	}
}

// 校验判据：过小/非 mmdb 的文件一律拒绝，避免把错误页写成数据库。
func TestValidateMMDBRejectsBadFile(t *testing.T) {
	bad := filepath.Join(t.TempDir(), "bad.mmdb")
	if err := os.WriteFile(bad, []byte("not-a-db"), 0o644); err != nil {
		t.Fatalf("准备坏文件失败: %v", err)
	}
	if err := validateMMDBFile(bad); err == nil {
		t.Fatal("过小/非法的 mmdb 必须校验失败")
	}
}
