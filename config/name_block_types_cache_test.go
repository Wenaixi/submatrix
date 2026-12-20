package config

import (
	"slices"
	"sync"
	"testing"
)

// 块类型全集的内容契约：与常量清单及 KnownPlatforms 的顺序完全一致。
func TestKnownNameBlockTypesValue(t *testing.T) {
	want := []string{
		NameBlockCountry, NameBlockCountryTag, NameBlockGroupName, NameBlockRawName,
		NameBlockSpeed, NameBlockPlatform, NameBlockISP, NameBlockIndex, NameBlockCustom,
	}
	for _, p := range KnownPlatforms() {
		want = append(want, PlatformNameBlockType(p))
	}
	if got := KnownNameBlockTypes(); !slices.Equal(got, want) {
		t.Fatalf("块类型全集不一致：got %v want %v", got, want)
	}
	for _, ty := range want {
		if !IsKnownNameBlockType(ty) {
			t.Errorf("已知块类型 %q 应合法", ty)
		}
	}
	if IsKnownNameBlockType("bogus") || IsKnownNameBlockType("") {
		t.Error("未知/空块类型应非法")
	}
}

// 调用方拿到返回值后随意修改（改元素、append）都不能污染内部缓存。
func TestKnownNameBlockTypesTamperProof(t *testing.T) {
	first := KnownNameBlockTypes()
	if len(first) == 0 {
		t.Fatal("块类型全集不应为空")
	}
	first[0] = "tampered"
	_ = append(first, "tampered-append")
	if again := KnownNameBlockTypes(); again[0] != NameBlockCountry {
		t.Fatalf("缓存被调用方污染：首元素变成 %q", again[0])
	}
	if IsKnownNameBlockType("tampered") {
		t.Fatal("缓存被调用方污染：篡改值被当成了合法类型")
	}
}

// 并发调用安全（配合 -race）：所有调用方看到的内容一致。
func TestKnownNameBlockTypesConcurrent(t *testing.T) {
	want := KnownNameBlockTypes()
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if got := KnownNameBlockTypes(); !slices.Equal(got, want) {
					t.Errorf("并发调用内容不一致：%v", got)
					return
				}
				if !IsKnownNameBlockType(NameBlockCountry) {
					t.Error("并发下 IsKnownNameBlockType 判定不一致")
					return
				}
			}
		}()
	}
	wg.Wait()
}

// 热路径不得因重建列表而分配（缓存生效的直接证据）。
func TestIsKnownNameBlockTypeNoAlloc(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		_ = IsKnownNameBlockType(NameBlockCountry)
	})
	if allocs != 0 {
		t.Fatalf("IsKnownNameBlockType 每次调用应零分配，实际 %.1f allocs/op", allocs)
	}
}

// EffectiveNameBlocks 的分配基准：块类型缓存前后的 allocs/op 对比证据。
func BenchmarkEffectiveNameBlocks(b *testing.B) {
	grp := ResolvedGroupConfig{NameBlocks: []NameBlock{
		{Type: NameBlockCountry}, {Type: NameBlockCountryTag}, {Type: NameBlockGroupName},
		{Type: NameBlockRawName}, {Type: NameBlockSpeed}, {Type: NameBlockPlatform},
		{Type: NameBlockISP}, {Type: NameBlockIndex}, {Type: NameBlockCustom},
		{Type: PlatformNameBlockType("openai")}, {Type: PlatformNameBlockType("netflix")},
	}}
	b.ReportAllocs()
	for b.Loop() {
		_ = grp.EffectiveNameBlocks()
	}
}
