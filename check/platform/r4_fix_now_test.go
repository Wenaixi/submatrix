package platform

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// PLATFORM-1：真实 cookie_requirements 只回 cookie_consent_required。
func TestR4OpenAICookiesRealShape(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"consent false", `{"cookie_consent_required":false}`, true},
		{"consent true", `{"cookie_consent_required":true}`, false},
		{"missing key", `{}`, false},
		{"string value", `{"cookie_consent_required":"false"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			withURL(t, &openaiCookiesURL, srv.URL)
			ok, err := CheckCookies(context.Background(), newTestClient())
			if err != nil || ok != tc.want {
				t.Fatalf("ok=%v err=%v want=%v", ok, err, tc.want)
			}
		})
	}
	if !clientServerStatusSupported([]byte(`{"status":"normal"}`)) {
		t.Fatal(`status "normal" 应为正向证据（旧实现红）`)
	}
	if openaiClientURL != "https://ios.chat.openai.com/public-api/mobile/server_status/v1" {
		t.Fatalf("clientURL 应为真路径，实际 %q", openaiClientURL)
	}
}

// PLATFORM-5：未知国家码不得假解锁。
func TestR4GeminiUnknownIsNoConclusion(t *testing.T) {
	if got := CheckGeminiByCountry("XAA"); got.Region != "" {
		t.Fatalf("未收录码应空结论，得 %+v", got)
	}
	if got := CheckGeminiByCountry("CN"); got.Access != AccessBlocked {
		t.Fatalf("CN 应 Blocked，得 %+v", got)
	}
	if got := CheckGeminiByCountry("US"); got.Access != AccessNormal || got.Region != "US" {
		t.Fatalf("US 应 Normal，得 %+v", got)
	}
	if got := CheckGeminiByCountry(""); got.Region != "" {
		t.Fatalf("空码应空结论，得 %+v", got)
	}
	if got := toAlpha2("XAA"); got != "" {
		t.Fatalf("toAlpha2 未知应空，得 %q", got)
	}
}

// PLATFORM-6：X 必须 POST + Bearer。
func TestR4CheckXPostBearer(t *testing.T) {
	var method, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, auth = r.Method, r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"guest_token":"x"}`)
	}))
	defer srv.Close()
	withURL(t, &xProbeURL, srv.URL)
	ok, err := CheckX(context.Background(), newTestClient())
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if method != http.MethodPost {
		t.Fatalf("应 POST，实际 %q", method)
	}
	if !strings.HasPrefix(auth, "Bearer ") || len(auth) <= len("Bearer ") {
		t.Fatalf("应带 Bearer 头，实际 %q", auth)
	}
	// 403 确定性口径不变。
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer srv2.Close()
	withURL(t, &xProbeURL, srv2.URL)
	ok, err = CheckX(context.Background(), newTestClient())
	if ok || err != nil {
		t.Fatalf("403 应 (false,nil)，实际 ok=%v err=%v", ok, err)
	}
	// 非 403 的可重试失败必须返回具体错误，而不是恒 nil（原断言恒真，删掉也无感）。
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer srv3.Close()
	withURL(t, &xProbeURL, srv3.URL)
	ok, err = CheckX(context.Background(), newTestClient())
	if ok || err == nil || !errors.Is(err, ErrRetryableStatus) {
		t.Fatalf("500 应 (false, ErrRetryableStatus)，实际 ok=%v err=%v", ok, err)
	}
}
