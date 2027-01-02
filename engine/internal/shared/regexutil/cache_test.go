package regexutil

import "testing"

func TestCacheReusesCompiledPatternsAndBoundsSize(t *testing.T) {
	cache := NewCache(64)
	first := cache.MustCompile("^foo[0-9]+$")
	second := cache.MustCompile("^foo[0-9]+$")
	if first != second {
		t.Fatal("expected identical compiled regexp pointer from cache")
	}
	long := cache.MustCompile("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if !long.MatchString("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa") {
		t.Fatal("expected oversized pattern to still compile and match")
	}
	for i := 0; i < maxPatterns+10; i++ {
		pattern := "^p" + string(rune('a'+(i%26))) + string(rune('0'+(i/26))) + "$"
		_ = cache.MustCompile(pattern)
	}
	if got := cache.recent.Len(); got != maxPatterns {
		t.Fatalf("cache len = %d, want %d", got, maxPatterns)
	}
}
