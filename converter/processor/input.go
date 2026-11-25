package processor

// Input 是处理管线的输入，对应官方 {$content, $files, $options, $file}。
//
// 官方 Ct.process 同时接受两种输入：
//   - 节点数组（普通订阅场景）
//   - 文件对象（配置文件改写场景，带 $content / $files）
//
// 文件对象形态里，Script Operator 会用 main(config) 改写整个配置文本。
// 取证见 substore-official-script-contract 记忆（bundle offset 2544291）。
type Input struct {
	// Content 是配置文件文本，文件模式下由脚本改写。
	Content string
	// Files 是同一份配置被切分出的文本片段（官方 $files 是字符串数组）。
	Files []string
	// Options 是请求上下文，对应官方 $options，含 _req。
	Options map[string]any
	// File 是文件配置对象，含 name / type 等字段。
	File map[string]any
}

// RunInput 执行算子序列，输入为文件对象形态。
//
// 与 Run 的区别：Run 只处理节点数组，遇到文件对象形态的算子直接跳过。
// RunInput 把文件对象一路传递，让 Script Operator 能改写 Content。
func RunInput(in Input, ops []Operator) (Input, error) {
	out := in
	for _, op := range ops {
		fn, ok := inputRegistry[op.Type]
		if !ok {
			continue
		}
		next, err := fn(out, op.Args)
		if err != nil {
			return out, err
		}
		out = next
	}
	return out, nil
}

// InputHandler 是文件对象形态算子的外部实现，与 ScriptHandler 同理用变量注入。
var InputHandler func(in Input, args map[string]any) (Input, error)

// inputRegistry 是能处理文件对象形态的算子表。
// 目前只有 Script Operator 具备这个能力，其余算子按原样透传。
var inputRegistry map[string]func(Input, map[string]any) (Input, error)

func init() {
	inputRegistry = map[string]func(Input, map[string]any) (Input, error){
		"Script Operator": func(in Input, args map[string]any) (Input, error) {
			if InputHandler == nil {
				return in, nil
			}
			return InputHandler(in, args)
		},
	}
}
