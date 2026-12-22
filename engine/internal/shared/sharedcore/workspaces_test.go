package sharedcore

import (
	"testing"
)

func TestGeneratedConfigHint(t *testing.T) {
	if !IsGeneratedConfigPath("./.nuxt/tsconfig.json") || IsGeneratedConfigPath("./tsconfig.json") {
		t.Error("IsGeneratedConfigPath")
	}
	if GeneratedConfigHint("x/.svelte-kit/tsconfig.json", true) != "Run `svelte-kit sync` for full coverage." || GeneratedConfigHint("", false) != "" {
		t.Error("GeneratedConfigHint")
	}
}
