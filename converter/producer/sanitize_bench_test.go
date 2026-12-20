package producer

import "testing"

// benchSanitizeSink 阻止编译器把 Replace 的结果优化掉。
var benchSanitizeSink string

// BenchmarkSanitizeLineValue 度量行式格式值清理的单次开销。
//
// 修改前 sanitizeLineValue 每次调用都执行 strings.NewReplacer（6 组规则，
// 内部要建一棵 trie）；修改后复用包级实例。配合 -benchmem 看 allocs/op
// 即可量化差异：无特殊字符的值优化后应为 0 allocs/op。
func BenchmarkSanitizeLineValue(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{"uuid_no_match", "a1b2c3d4-e5f6-7890-abcd-ef1234567890"},
		{"comma_percent", "abc,def%2Cghi"},
		{"newline_tab", "line1\r\nline2\ttab"},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				benchSanitizeSink = sanitizeLineValue(c.in)
			}
		})
	}
}
