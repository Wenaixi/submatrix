package app

// APPWEB-11：sensitiveConfigKeys 靠人工维护，没有任何防漂移约束。
// 历史上 s3 的访问凭据被写成 "s3-access-key"（真实标签是 "s3-access-id"），
// 正则永远不命中，Access ID 以明文经 /api/config 下发；worker-token 与
// mihomo-api-secret 则完全漏登记。
//
// 本测试用反射枚举 config 包所有结构体的 yaml 标签，做双向校验：
//  1. 清单里的每一项都必须真实存在 —— 拼错立刻失败；
//  2. 所有形似凭据的标签都必须已登记 —— 新增凭据字段漏登记立刻失败。

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
)

// credentialLikeTag 匹配「名字本身就说明是凭据」的 yaml 标签。
// 只在标签名上匹配，因此不会因为字段值或注释而误报。
var credentialLikeTag = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[-_]?key|access[-_]?id|username)`)

// collectYamlTags 递归收集类型里的全部 yaml 标签名。
// seen 防自引用结构死循环；只关心标签，不关心具体类型语义。
func collectYamlTags(t reflect.Type, out map[string]bool, seen map[reflect.Type]bool) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		collectYamlTags(t.Elem(), out, seen)
		return
	case reflect.Struct:
	default:
		return
	}
	if seen[t] {
		return
	}
	seen[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if tag := f.Tag.Get("yaml"); tag != "" {
			name := strings.Split(tag, ",")[0]
			if name != "" && name != "-" {
				out[name] = true
			}
		}
		collectYamlTags(f.Type, out, seen)
	}
}

func TestSensitiveConfigKeysMatchYamlTags(t *testing.T) {
	tags := make(map[string]bool)
	collectYamlTags(reflect.TypeOf(config.Config{}), tags, make(map[reflect.Type]bool))
	if len(tags) == 0 {
		t.Fatal("未枚举到任何 yaml 标签，反射入口已失效")
	}

	listed := make(map[string]bool)
	for _, k := range sensitiveConfigKeys {
		if !tags[k] {
			t.Errorf("sensitiveConfigKeys 中的 %q 不是任何真实 yaml 标签（拼写漂移？）", k)
		}
		if listed[k] {
			t.Errorf("sensitiveConfigKeys 重复登记 %q", k)
		}
		listed[k] = true
	}

	for tag := range tags {
		if credentialLikeTag.MatchString(tag) && !listed[tag] {
			t.Errorf("疑似凭据的 yaml 标签 %q 未登记进 sensitiveConfigKeys，会以明文经 /api/config 下发", tag)
		}
	}

	// 列表形态的敏感键同样必须指向真实标签（脱敏走另一条路径，但键名不能拼错）。
	for _, k := range listSensitiveKeys {
		if !tags[k] {
			t.Errorf("listSensitiveKeys 中的 %q 不是任何真实 yaml 标签", k)
		}
	}
}
