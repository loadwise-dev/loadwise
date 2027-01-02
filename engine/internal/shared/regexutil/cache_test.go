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
	if got := cache.recent.Len(); got != 1 {
		t.Fatalf("cache len = %d after an oversized pattern, want 1", got)
	}
	for i := 0; i < maxPatterns+10; i++ {
		pattern := "^p" + string(rune('a'+(i%26))) + string(rune('0'+(i/26))) + "$"
		_ = cache.MustCompile(pattern)
	}
	if got := cache.recent.Len(); got != maxPatterns || len(cache.entries) != maxPatterns {
		t.Fatalf("cache len = %d with %d entries, want %d", got, len(cache.entries), maxPatterns)
	}
	if cache.MustCompile("^foo[0-9]+$") == first {
		t.Fatal("expected the least recently used pattern to be dropped")
	}
}
