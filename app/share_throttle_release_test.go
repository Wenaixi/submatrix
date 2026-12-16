package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/config"
	"github.com/gin-gonic/gin"
)

// R8 app NEW-1：两 handler 的 allow 预占必须经 release 统一兜底。
// 反复错密走满阻塞后，条目 pending 必须归零（否则 gcLocked 永不删该条目，
// 饱和后假性限流不可自愈）。修复前（无 release 接线）pending 残留可失败。
func TestShareThrottleReleaseSettlesPending(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	restoreGlobalConfig(t)
	config.GlobalConfig = &config.Config{SharePassword: "strong-password-123"}

	prev := globalShareThrottle
	globalShareThrottle = &shareThrottle{entries: make(map[string]*shareThrottleEntry)}
	t.Cleanup(func() { globalShareThrottle = prev })

	r := shareThrottleTestRouter(t, &App{}, dir)
	post := func(code string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"code": code})
		req := httptest.NewRequest(http.MethodPost, SubPath+"/verify", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.99:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for i := 0; i < 5; i++ {
		if w := post("wrong-password"); w.Code != http.StatusFound {
			t.Fatalf("第 %d 次错密应 302，实际 %d", i+1, w.Code)
		}
	}
	src := "203.0.113.99"
	globalShareThrottle.lock.Lock()
	st := globalShareThrottle.entries[src]
	var pending int
	if st != nil {
		pending = st.pending
	}
	globalShareThrottle.lock.Unlock()
	if pending != 0 {
		t.Fatalf("五次失败结算后 pending 应归零（release 兜底），实际 pending=%d entry=%+v", pending, st)
	}
	// 窗口过期清理必须能回收该条目（requires pending==0）。
	globalShareThrottle.gcLocked(time.Now().Add(shareThrottleWindow + time.Minute))
	globalShareThrottle.lock.Lock()
	_, exists := globalShareThrottle.entries[src]
	globalShareThrottle.lock.Unlock()
	if exists {
		t.Fatal("窗口过期后条目应被 GC 回收（pending 残留则永不回收）")
	}
}
