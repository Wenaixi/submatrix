package app

// 本文件锁定 Go 模板补回 Vite modulepreload 的行为。
//
// 数据源是构建产出的入口 HTML（不是 .vite/manifest.json：点号目录不会被
// //go:embed static/* 嵌入，生产运行时读不到）。测试用 fstest.MapFS 构造
// 「清单存在 / 缺失 / 畸形」三种形态，确保缺失时静默降级而不是 panic。

import (
	"bytes"
	"html/template"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Wenaixi/submatrix/webui"
)

func TestModulePreloads(t *testing.T) {
	const entry = "static/dist/index.html"

	tests := []struct {
		name  string
		files fstest.MapFS
		want  []string
	}{
		{
			name: "清单存在时按出现顺序提取并补挂载前缀",
			files: fstest.MapFS{
				entry: {Data: []byte(`<script type="module" crossorigin src="/app.js"></script>
<link rel="modulepreload" crossorigin href="/chunks/ErrorBoundary.aaaa.js">
<link rel="modulepreload" crossorigin href="/chunks/shareUrl.bbbb.js">`)},
			},
			want: []string{
				"/static/dist/chunks/ErrorBoundary.aaaa.js",
				"/static/dist/chunks/shareUrl.bbbb.js",
			},
		},
		{
			name:  "清单缺失时返回空且不 panic",
			files: fstest.MapFS{},
			want:  nil,
		},
		{
			name: "非 modulepreload 与危险 href 一律忽略",
			files: fstest.MapFS{
				entry: {Data: []byte(`<link rel="stylesheet" href="/app.css">
<link rel="modulepreload" href="https://evil.example/x.js">
<link rel="modulepreload" href="//evil.example/x.js">
<link rel="modulepreload" href="/chunks/../../etc/passwd">
<link rel="modulepreload" href="/chunks/x.js?token=1">
<link rel="modulepreload" href="/chunks/ok.js">`)},
			},
			want: []string{"/static/dist/chunks/ok.js"},
		},
		{
			name: "重复链接只保留一次",
			files: fstest.MapFS{
				entry: {Data: []byte(`<link rel="modulepreload" href="/chunks/dup.js">
<link rel="modulepreload" href="/chunks/dup.js">`)},
			},
			want: []string{"/static/dist/chunks/dup.js"},
		},
		{
			name: "无 href 的畸形标签跳过",
			files: fstest.MapFS{
				entry: {Data: []byte(`<link rel="modulepreload" crossorigin>`)},
			},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := modulePreloads(tt.files, entry)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("modulePreloads() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// TestPagePreloadsRealEntry 对真实内嵌产物做常驻断言：
// 入口 HTML 必须至少提取出一条 modulepreload，且全部挂在 /static/dist 下。
// 只断言前缀与数量，不依赖具体哈希，重建前端产物不会让本用例变脆。
func TestPagePreloadsRealEntry(t *testing.T) {
	got := pagePreloads("static/dist/index.html")
	if len(got) == 0 {
		t.Fatal("真实入口 HTML 应至少提取出一条 modulepreload（内嵌产物缺失或格式变化）")
	}
	for _, p := range got {
		if !strings.HasPrefix(p, "/static/dist/") {
			t.Fatalf("modulepreload 路径必须以 /static/dist/ 开头，实际 %q", p)
		}
	}
}

// TestModulePreloadTemplates 验证真实模板确实消费 Preloads：
// 有数据时输出标签，无数据时不留痕迹。
func TestModulePreloadTemplates(t *testing.T) {
	tpl := template.Must(template.New("").ParseFS(webui.TemplatesFS, TemplatePattern))

	for _, name := range []string{"admin.html", "analysis.html", "login.html", "setup.html"} {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tpl.ExecuteTemplate(&buf, name, map[string]any{
				"Preloads": []string{"/static/dist/chunks/x.js"},
			}); err != nil {
				t.Fatalf("渲染失败: %v", err)
			}
			if !strings.Contains(buf.String(), `<link rel="modulepreload" href="/static/dist/chunks/x.js">`) {
				t.Fatalf("模板未输出 modulepreload 标签")
			}

			buf.Reset()
			if err := tpl.ExecuteTemplate(&buf, name, map[string]any{}); err != nil {
				t.Fatalf("空数据渲染失败: %v", err)
			}
			if strings.Contains(buf.String(), "modulepreload") {
				t.Fatalf("空数据时不应输出 modulepreload")
			}
		})
	}
}
