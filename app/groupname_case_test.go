package app

// config-utils-05 残留：WebUI 保存入口的组名判重必须大小写不敏感。
// output/groups/<name>/ 在 Windows 与默认 macOS 上大小写不敏感，A 与 a
// 会落进同一目录互相覆盖；subctl validate 已按 ToLower 归一，
// saveGroupsHandler 此前仍按字面量比较。

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// configPath 故意指向非法 YAML：旧实现能通过判重、继续读盘并在解析时
// 返回 500；新实现在任何磁盘操作之前就以 400 拒绝。断言 400 且文案含
// 「大小写」，才能确认命中的是判重分支而不是别的 400。
func TestSaveGroupsRejectsCaseInsensitiveDuplicateNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newBrokenApp(t)

	body := `{"groups":[
		{"name":"A","urls":["https://example.com/a.yaml"]},
		{"name":"a","urls":["https://example.com/a.yaml"]}
	]}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/groups", bytes.NewBufferString(body))
	c.Request.Header.Set("Content-Type", "application/json")

	a.saveGroupsHandler(c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("大小写不同的同名组必须 400，实际 %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "大小写") {
		t.Fatalf("错误文案应说明大小写不敏感，实际 %s", w.Body.String())
	}
}
