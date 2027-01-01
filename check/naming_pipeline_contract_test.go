package check

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Wenaixi/submatrix/config"
	"github.com/Wenaixi/submatrix/utils"
	"github.com/oschwald/maxminddb-golang/v2"
)

// 共享命名最终化样本的结构，与 testdata/naming_pipeline_contract.json 对齐。
type namingPipelineContract struct {
	Version int                          `json:"version"`
	Cases   []namingPipelineContractCase `json:"cases"`
}

type namingPipelineContractCase struct {
	ID    string                       `json:"id"`
	Group namingPipelineContractGroup  `json:"group"`
	Nodes []namingPipelineContractNode `json:"nodes"`
	Want  []string                     `json:"want"`
}

type namingPipelineContractGroup struct {
	Name        string          `json:"name"`
	Blocks      json.RawMessage `json:"blocks"`
	Separator   *string         `json:"separator"`
	EnhancedTag bool            `json:"enhancedTag"`
	UnifyName   bool            `json:"unifyName"`
	NodePrefix  string          `json:"nodePrefix"`
	Suffix      string          `json:"suffix"`
	CheckSpeed  bool            `json:"checkSpeed"`
	MediaCheck  bool            `json:"mediaCheck"`
	ISPCheck    bool            `json:"ispCheck"`
	ISPMode     *string         `json:"ispMode"`
	Platforms   []string        `json:"platforms"`
}

type namingPipelineContractNode struct {
	RawName        string `json:"rawName"`
	Country        string `json:"country"`
	CountryCodeTag string `json:"countryCodeTag"`
	Speed          int    `json:"speed"`
	ISPTag         string `json:"ispTag"`
}

// TestNamingPipelineContract 用 Go 真实命名链路执行共享样本：
// OriginDefaultConfig 副本 → config.ResolveGroup → 真实 updateProxyName → utils.FinalizeNodeNames。
// 本测试不并行（locInfoQuery 是包级替身），不替身任何命名规则。
func TestNamingPipelineContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "naming_pipeline_contract.json"))
	if err != nil {
		t.Fatalf("读取共享命名样本失败: %v", err)
	}
	var contract namingPipelineContract
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatalf("解析共享命名样本失败: %v", err)
	}
	if len(contract.Cases) == 0 {
		t.Fatal("共享命名样本 cases 不能为空")
	}
	seenIDs := make(map[string]bool, len(contract.Cases))
	for _, c := range contract.Cases {
		if c.ID == "" {
			t.Fatal("共享命名样本存在空 id")
		}
		if seenIDs[c.ID] {
			t.Fatalf("共享命名样本 id 重复: %s", c.ID)
		}
		seenIDs[c.ID] = true
	}

	// 位置查询只替身外部网络并固定返回空值；测试结束还原包级函数。
	origLocInfoQuery := locInfoQuery
	locInfoQuery = func(_ *http.Client, _ *maxminddb.Reader, _ context.Context, _, _ string, _ bool, _ string) (string, string, string, string, error) {
		return "", "", "", "", nil
	}
	t.Cleanup(func() { locInfoQuery = origLocInfoQuery })

	boolPtr := func(v bool) *bool { return &v }
	stringPtr := func(v string) *string { return &v }

	for _, c := range contract.Cases {
		t.Run(c.ID, func(t *testing.T) {
			global := *config.OriginDefaultConfig
			global.SpeedTestURL = "https://example.invalid/naming-pipeline-contract"
			global.NameBlocks = append([]config.NameBlock(nil), config.OriginDefaultConfig.NameBlocks...)
			global.Platforms = append([]string(nil), c.Group.Platforms...)
			global.MediaCheck = false
			global.ISPCheck = false
			global.ISPMode = "auto"
			global.EnhancedTag = false
			global.UnifyName = false
			global.NodePrefix = ""
			global.Suffix = ""

			// blocks 三态：缺省/null → nil（继承全局默认六块）；[] → 非 nil 空（走旧规则）；非空 → 块模式。
			var blocks []config.NameBlock
			trimmed := bytes.TrimSpace(c.Group.Blocks)
			if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
				if err := json.Unmarshal(trimmed, &blocks); err != nil {
					t.Fatalf("解析 blocks 失败: %v", err)
				}
				if blocks == nil {
					blocks = []config.NameBlock{}
				}
			}

			grp := config.GroupConfig{
				Name:        c.Group.Name,
				NameBlocks:  blocks,
				Separator:   c.Group.Separator,
				EnhancedTag: boolPtr(c.Group.EnhancedTag),
				UnifyName:   boolPtr(c.Group.UnifyName),
				NodePrefix:  stringPtr(c.Group.NodePrefix),
				Suffix:      stringPtr(c.Group.Suffix),
				CheckSpeed:  boolPtr(c.Group.CheckSpeed),
				MediaCheck:  boolPtr(c.Group.MediaCheck),
				ISPCheck:    boolPtr(c.Group.ISPCheck),
				ISPMode:     c.Group.ISPMode,
			}
			resolved := config.ResolveGroup(grp, global)
			pc := &ProxyChecker{grp: resolved}

			nodes := make([]map[string]any, 0, len(c.Nodes))
			for _, n := range c.Nodes {
				res := &Result{
					Proxy:          map[string]any{"name": n.RawName},
					Country:        n.Country,
					CountryCodeTag: n.CountryCodeTag,
					ISPTag:         n.ISPTag,
				}
				pc.updateProxyName(res, &ProxyClient{Client: &http.Client{}}, n.Speed, nil, "", "", context.Background())
				nodes = append(nodes, res.Proxy)
			}
			utils.FinalizeNodeNames(nodes, resolved.EffectiveSeparator())

			if len(nodes) != len(c.Want) {
				t.Fatalf("节点数 = %d, want %d", len(nodes), len(c.Want))
			}
			for i, want := range c.Want {
				got, _ := nodes[i]["name"].(string)
				if got != want {
					t.Errorf("第 %d 个节点名 = %q, want %q", i+1, got, want)
				}
				if strings.ContainsRune(got, '\x00') {
					t.Errorf("第 %d 个节点名仍含 NUL/占位符: %q", i+1, got)
				}
			}
		})
	}
}
