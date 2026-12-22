package platform

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// roundTripFunc 让测试用一个纯函数伪造 HTTP 往返，不依赖外网。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// TestGetGoogleCountryParsesAlpha3 固定 GetGoogleCountry 的解析契约：
// policies.google.com 正文里给出的是 alpha-3，函数对外必须返回 alpha-2；
// 查不到的 alpha-3 返回空串，不能把 alpha-3 原样漏给按 alpha-2 解析的下游。
func TestGetGoogleCountryParsesAlpha3(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"已知国家码转 alpha-2", `2,1,200,"CHN",null`, "CN"},
		{"未知国家码返回空串", `2,1,200,"XYZ",null`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(tc.body)),
					Request:    req,
				}, nil
			})}
			got, err := GetGoogleCountry(context.Background(), client)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("GetGoogleCountry() = %q, want %q", got, tc.want)
			}
		})
	}
}
