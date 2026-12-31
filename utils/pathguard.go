package utils

import (
	"os"
	"path/filepath"
	"strings"
)

// WithinDir 判断 target 是否位于 dir 之内（且不是 dir 自身）。
//
// 判据：filepath.Rel 之后拒绝错误、绝对相对路径、"." 与以 ".." 开头的相对路径。
// 字符串前缀比较（HasPrefix）做不到这件事：output/groups/g10/x.yaml 以
// output/groups/g1 开头，却是兄弟目录不是子路径；分隔符写法差异（正反斜杠、
// 大小写）也会让前缀比较失真。
//
// 这是全仓唯一的词法判界内核：app 的 validateUnderDir/resolveUnderDir 与
// save 的 readFileWithinDir 都经由它，调用方不得再自写 Rel 比较。真实路径
// （符号链接）判界由调用方在 EvalSymlinks 之后再调一次这里完成。
func WithinDir(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	if err != nil || filepath.IsAbs(rel) || rel == "." {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}