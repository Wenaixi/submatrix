package script

// 内部测试：需要访问 scriptTimeout 才能在毫秒级验证超时，
// 否则 while(true) 用例要真等 5 秒。

import (
	"testing"
	"time"

	"github.com/Wenaixi/submatrix/converter/model"
)

// TestOperatorScriptTimeout 锁定死循环脚本会被超时打断：
// goja 没有内建超时，裸 RunString 会让 while(true){} 永久占住 goroutine。
func TestOperatorScriptTimeout(t *testing.T) {
	old := scriptTimeout
	scriptTimeout = 50 * time.Millisecond
	defer func() { scriptTimeout = old }()

	ps := []model.Proxy{model.Normalize(map[string]any{
		"name": "n", "type": "ss", "server": "1.2.3.4", "port": 1,
	})}
	type outcome struct {
		got []model.Proxy
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		got, err := Operator(ps, map[string]any{"content": "while (true) {}"})
		ch <- outcome{got, err}
	}()
	select {
	case o := <-ch:
		if o.err != nil {
			t.Fatalf("超时不应让整条链路失败: %v", o.err)
		}
		if len(o.got) != 1 {
			t.Fatalf("超时节点应按原样保留，实际 %d 个", len(o.got))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("死循环未被超时打断（RunString 无 Interrupt 时永久占住 goroutine）")
	}
}
