package functioncache

import (
	"encoding/binary"
	"testing"
)

func TestSmallerCheckAfterOverflowKeepsRecomputedFacts(t *testing.T) {
	large := New(nil)
	for i := 0; i <= maxFacts; i++ {
		var key digest
		binary.LittleEndian.PutUint64(key[:], uint64(i))
		large.include(key, false)
	}

	// The first snapshot contains only even keys. Revisit two hits and two
	// misses, with duplicate visits as if the same files were in two shards.
	current := New(large.Encode())
	revisited := []digest{{0}, {1}, {2}, {3}}
	for _, key := range revisited {
		_, reused := current.previous[key]
		current.include(key, reused)
		current.include(key, reused)
	}
	previous, reused, recorded := current.Stats()
	if previous != maxFacts/2+1 || reused != 2 || recorded != len(revisited) {
		t.Fatalf("previous=%d, reused=%d, recorded=%d", previous, reused, recorded)
	}

	restored := New(current.Encode())
	if len(restored.previous) != len(revisited) {
		t.Fatalf("expected only the revisited facts, got %d", len(restored.previous))
	}
	for _, key := range revisited {
		if _, found := restored.previous[key]; !found {
			t.Errorf("revisited key %d missing after restore", key[0])
		}
	}
}
