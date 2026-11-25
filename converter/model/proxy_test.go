package model_test

import (
	"testing"

	"github.com/Wenaixi/submatrix/converter/model"
)

func TestNormalizeKeepsUnknownFields(t *testing.T) {
	raw := map[string]any{
		"name": "HK-01", "type": "ss", "server": "1.2.3.4", "port": 443,
		"cipher": "aes-128-gcm", "password": "pw",
		"x-custom": "keep-me",
	}
	p := model.Normalize(raw)
	if p.Name() != "HK-01" {
		t.Fatalf("Name = %q, want HK-01", p.Name())
	}
	if p.Type() != "ss" {
		t.Fatalf("Type = %q, want ss", p.Type())
	}
	got := p.ToMap()
	if got["x-custom"] != "keep-me" {
		t.Fatalf("x-custom = %v, want keep-me", got["x-custom"])
	}
}

func TestNormalizeDefaultsEmptyName(t *testing.T) {
	p := model.Normalize(map[string]any{"type": "ss", "server": "1.2.3.4", "port": 443})
	if p.Name() == "" {
		t.Fatal("Name 为空，期望用 server:port 兜底")
	}
}

func TestNormalizeDoesNotMutateInput(t *testing.T) {
	raw := map[string]any{"name": "A", "type": "ss"}
	p := model.Normalize(raw)
	p.Set("name", "B")
	if raw["name"] != "A" {
		t.Fatal("Normalize 不应改写调用方传入的 map")
	}
}
