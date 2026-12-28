package script

import (
	"log/slog"

	"github.com/Wenaixi/submatrix/converter/processor"
)

// init 挂载文件对象形态的 Script Operator 实现。
func init() {
	processor.InputHandler = runFileMode
}

// runFileMode 实现官方的文件改写分支。
//
// 官方 nodeFunc 的真实代码（bundle offset 2544291）：
//
//	if (input && (input.$files || input.$content)) {
//	    let { $content, $files, $options, $file } = input
//	    if (['mihomoConfig','mihomoProfile'].includes($file?.type)) {
//	        // 脚本体
//	        if (typeof main === 'function') {
//	            config = ProxyUtils.yaml.safeLoad($content)
//	            $content = ProxyUtils.yaml.safeDump(await main(config || {}))
//	        }
//	    } else {
//	        // 脚本体
//	    }
//	    return { $content, $files, $options, $file }
//	}
//
// 注意 mihomo 分支里的 main() 只在脚本定义了 main 时调用；
// 其它文件类型直接执行脚本体，脚本自己改 $content。
func runFileMode(in processor.Input, args map[string]any) (processor.Input, error) {
	if args == nil {
		return in, nil
	}
	// mode=link 是覆写链接形态，由 filegen 处理
	if mode, _ := args["mode"].(string); mode == "link" {
		return in, nil
	}
	code, _ := args["content"].(string)
	if code == "" {
		return in, nil
	}

	arguments := map[string]any{}
	for k, v := range args {
		if k == "content" || k == "mode" {
			continue
		}
		arguments[k] = v
	}

	e := New()
	_ = e.SetGlobal("$content", in.Content)
	_ = e.SetGlobal("$files", in.Files)
	_ = e.SetGlobal("$file", in.File)
	e.injectScriptGlobals(arguments, in.Options)

	fileType, _ := in.File["type"].(string)
	// mihomo 类型走 main(config) 改写；其它类型直接执行脚本体
	if fileType == "mihomoConfig" || fileType == "mihomoProfile" {
		code = wrapMainForm(code)
	}

	// 文件模式脚本同样受超时/中断预算约束，避免死循环卡死进程（#17）。
	if _, err := e.runWithBudget(code); err != nil {
		slog.Warn("文件模式脚本执行失败，配置按原样保留", "type", fileType, "err", err)
		return in, nil
	}

	// 取回脚本改过的 $content
	if exported, err := e.GetGlobal("$content"); err == nil {
		if s, ok := exported.(string); ok {
			in.Content = s
		}
	}
	return in, nil
}

// wrapMainForm 把脚本包装成官方形态：
// 定义 main 函数时解析 $content 传进去，用返回值重新序列化。
//
// 这段包装的真实语义来自官方 nodeFunc（见函数顶部注释），
// 不能简化成「直接调用 main」，因为官方对解析失败是容错的：
// safeLoad 失败只用 console.log，仍然传空对象给 main。
func wrapMainForm(code string) string {
	return code + `
;(function () {
    if (typeof main !== "function") { return; }
    var config;
    if ($content) {
        try { config = ProxyUtils.yaml.safeLoad($content); }
        catch (e) { console.log(e && e.message ? e.message : e); }
    }
    $content = ProxyUtils.yaml.safeDump(main(config || {}));
})();
`
}
