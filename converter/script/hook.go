package script

import (
	"github.com/Wenaixi/submatrix/converter/processor"
)

// init 把脚本算子挂到 processor 的处理器上。
//
// 用 init 注入而不是让 processor 直接 import script，是为了避免
// processor 与 script 之间形成循环依赖。只要程序里 import 了 script 包，
// Script Operator 就会自动获得脚本执行能力；没 import 时按透传处理，
// 不影响主链路。
func init() {
	processor.ScriptHandler = Operator
}
