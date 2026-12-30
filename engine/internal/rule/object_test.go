package rule

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestObjectKeysMatchJSONEncoding(t *testing.T) {
	keys := []string{
		"", "file", " ", "  two words  ", "<>&", "ملف", "café", "a😀b",
		"a\u2028b\u2029c", "quote\"slash\\", "one\ntwo", "\xc0\x80",
	}
	for value := range 256 {
		keys = append(keys, "left"+string([]byte{byte(value)})+"right")
	}
	for _, key := range keys {
		finding := EmptyFinding().Set(key, NewObject().Set(key, 1))
		reference := map[string]map[string]int{key: {key: 1}}
		var expected bytes.Buffer
		encoder := json.NewEncoder(&expected)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(reference); err != nil {
			t.Fatal(err)
		}
		got, err := finding.MarshalJSON()
		if err != nil || !bytes.Equal(got, bytes.TrimSuffix(expected.Bytes(), []byte("\n"))) {
			t.Fatalf("key %q: got %q and %v, want %q", key, got, err, expected.String())
		}
		wire, err := json.Marshal(reference)
		if err != nil {
			t.Fatal(err)
		}
		got, err = json.Marshal(finding)
		if err != nil || !bytes.Equal(got, wire) {
			t.Fatalf("wire key %q: got %q and %v, want %q", key, got, err, wire)
		}
	}
}

func BenchmarkFindingJSON(benchmark *testing.B) {
	small := NewFinding("src/app.ts", 12, 3, "numeric-sort-for-extreme", "Use a linear pass to find the maximum.")
	details := NewObject().Set("queryCount", 5).Set("name", "findMany").Set("callers", []string{"getOrders", "getUsers"})
	expanded := NewFinding("src/database.ts", 41, 10, "known-reads-awaited-serially", "The queries can run concurrently.").
		Set("details", details).Set("impact", "medium").Set("confidence", "high").Set("contextualReason", Undefined)
	localized := NewFinding("src/مستخدم.ts", 3, 8, "rule", "Check \"مرحبا\"\n<a> & 😀").
		Set("café", "yes").Set("a\u2028b", 3).Set("escaped\"key", true)
	findings := []*Finding{small, expanded, localized}
	for index, name := range []string{"short", "details", "unicode"} {
		benchmark.Run(name, func(benchmark *testing.B) {
			benchmark.ReportAllocs()
			for benchmark.Loop() {
				if _, err := findings[index].MarshalJSON(); err != nil {
					benchmark.Fatal(err)
				}
			}
		})
	}
	benchmark.Run("wire", func(benchmark *testing.B) {
		benchmark.ReportAllocs()
		for benchmark.Loop() {
			if _, err := json.Marshal(findings); err != nil {
				benchmark.Fatal(err)
			}
		}
	})
}
