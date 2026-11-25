package parser_test

import (
	"encoding/base64"
	"strings"
)

// b64 用标准 base64 编码，并去掉 padding。
// VMess 的 URI 约定使用无 padding 的 base64，这里模拟真实订阅的写法。
func b64(s string) string {
	return strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(s)), "=")
}
