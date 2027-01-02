package functioncache

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseFile(text string) *ast.SourceFile {
	const name = "/service.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, text, core.ScriptKindTS)
}

func sampleFunction(name string) string {
	return "export function " + name + "() { let total = 0;" + strings.Repeat("total += 1;", 24) + "return total; }"
}

func TestDeclarationFingerprint(t *testing.T) {
	const fact = NoSuspiciousLogic
	original := sampleFunction("sum")
	source := parseFile("const id=1;\n" + original)
	declaration := source.Statements.Nodes[1]
	cold := New(nil)
	cold.Remember(source, declaration, fact)
	encoded := cold.Encode()
	if len(encoded) != sha256.Size || cold.Unchanged(source, declaration, fact) {
		t.Fatal("only the preceding snapshot can satisfy a lookup")
	}
	for _, sample := range []struct {
		name, text string
		want       bool
	}{
		{"unchanged", "const id=1;\n" + original, true},
		{"offset only", "const id=10001;\n" + original, true},
		{"body edit", "const id=1;\n" + strings.Replace(original, "+= 1", "+= 2", 1), false},
		{"shortened", "const id=1;\nexport function sum() {return 1;}", false},
		{"recovery", "const id=1;\n" + original + "\nconst missing = ;", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			file := parseFile(sample.text)
			next := New(encoded)
			if next.Unchanged(file, file.Statements.Nodes[1], fact) != sample.want {
				t.Errorf("unexpected reuse for %s", sample.name)
			}
			if bytes.Equal(next.Encode(), encoded) != sample.want {
				t.Error("removed or changed function retained stale facts")
			}
		})
	}
}

func TestDeclarationFingerprintUsesSourceBytesAndFileContext(t *testing.T) {
	const prefix = "const label = '東京';\n"
	body := strings.Replace(sampleFunction("title"), "return total;", "return 'été';", 1)
	source := parseFile(prefix + body)
	index := New(nil)
	index.Remember(source, source.Statements.Nodes[1], NoCalls)
	snapshot := index.Encode()
	const renamedPath = "/café.ts"
	renamed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: renamedPath, Path: renamedPath}, prefix+body, core.ScriptKindTS)
	for _, sample := range []struct {
		name string
		file *ast.SourceFile
		want bool
	}{
		{"multibyte sibling shift", parseFile("const label = '🚲東京';\n" + body), true},
		{"same byte length body edit", parseFile(prefix + strings.Replace(body, "été", "étà", 1)), false},
		{"renamed file", renamed, false},
	} {
		if len(sample.file.Diagnostics()) != 0 || New(snapshot).Unchanged(sample.file, sample.file.Statements.Nodes[1], NoCalls) != sample.want {
			t.Errorf("unexpected parse or reuse for %s", sample.name)
		}
	}
}

func TestTrailingExportInvalidatesScriptFact(t *testing.T) {
	// Only a sibling changes the module status. The function bytes stay identical.
	plain := strings.TrimPrefix(sampleFunction("sum"), "export ")
	script := parseFile(plain)
	module := parseFile(plain + "\nexport {};")
	if script.ExternalModuleIndicator != nil || module.ExternalModuleIndicator == nil {
		t.Fatal("expected the trailing export to change module status")
	}
	index := New(nil)
	index.Remember(script, script.Statements.Nodes[0], NoCalls)
	snapshot := index.Encode()
	if len(snapshot) == 0 || New(snapshot).Unchanged(module, module.Statements.Nodes[0], NoCalls) {
		t.Fatal("script fact must not carry into a module")
	}
}

func TestSuccessiveSnapshotsDropDeletedAndMalformedInput(t *testing.T) {
	first := sampleFunction("first")
	both := first + "\n" + sampleFunction("second")
	var snapshot []byte
	for _, edit := range []struct {
		name, source string
		hits         []bool
		malformed    bool
	}{
		{"initial", both, []bool{false, false}, false},
		{"delete second", first, []bool{true}, false},
		{"restore second", both, []bool{true, false}, false},
		{"unfinished edit", both + "\nconst missing = ;", []bool{false, false}, true},
		{"repair", both, []bool{false, false}, false},
		{"after repair", both, []bool{true, true}, false},
	} {
		file := parseFile(edit.source)
		if (len(file.Diagnostics()) != 0) != edit.malformed {
			t.Fatalf("%s: unexpected parse diagnostics", edit.name)
		}
		index := New(snapshot)
		for position, want := range edit.hits {
			declaration := file.Statements.Nodes[position]
			hit := index.Unchanged(file, declaration, NoCalls)
			if hit != want {
				t.Fatalf("%s: declaration %d reused=%t, want %t", edit.name, position, hit, want)
			}
			if !hit {
				index.Remember(file, declaration, NoCalls)
			}
		}
		snapshot = index.Encode()
		if edit.malformed && len(snapshot) != 0 {
			t.Fatal("remembered facts from a malformed file")
		}
	}
}

func TestConcurrentChecksPreserveObservedFunctionsOnly(t *testing.T) {
	source := parseFile(sampleFunction("items") + "\n" + sampleFunction("rows"))
	known := New(nil)
	for _, fn := range source.Statements.Nodes {
		known.Remember(source, fn, NoSuspiciousLogic)
	}
	encoded := known.Encode()
	previous := New(encoded)
	clear(encoded)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for _, fn := range source.Statements.Nodes {
				if !previous.Unchanged(source, fn, NoSuspiciousLogic) {
					t.Error("lost a known declaration")
				}
			}
		})
	}
	workers.Wait()
	if available, reused, recorded := previous.Stats(); available != 2 || reused != 2 || recorded != 2 {
		t.Fatalf("distinct previous=%d, reused=%d, recorded=%d", available, reused, recorded)
	}
	if !bytes.Equal(previous.Encode(), known.Encode()) {
		t.Fatal("schedule changed cache encoding")
	}
}

func TestStatsSeparateCarriedFactsFromRecomputedFacts(t *testing.T) {
	file := parseFile(sampleFunction("rows"))
	declaration := file.Statements.Nodes[0]
	first := New(nil)
	first.Remember(file, declaration, NoCalls)
	second := New(first.Encode())
	if second.Unchanged(file, declaration, SoleReturnCall) || !second.Unchanged(file, declaration, NoCalls) {
		t.Fatal("reused a different call shape")
	}
	second.Remember(file, declaration, NoCalls)
	second.Remember(file, declaration, NoSuspiciousLogic)
	if available, reused, recorded := second.Stats(); available != 1 || reused != 1 || recorded != 2 {
		t.Fatalf("previous=%d, reused=%d, recorded=%d", available, reused, recorded)
	}
}

func TestOversizedOrPartialIndexIsDiscarded(t *testing.T) {
	for _, size := range []int{sha256.Size + 1, (maxFacts + 1) * sha256.Size} {
		if len(New(make([]byte, size)).previous) != 0 {
			t.Fatal("unexpected partial decode")
		}
	}
}

func TestOverflowKeepsSmallestFittingPrefix(t *testing.T) {
	index := New(nil)
	want := New(nil)
	for i := 0; i <= maxFacts; i++ {
		var key digest
		binary.LittleEndian.PutUint64(key[:], uint64(i))
		index.include(key, false)
		if i%2 == 0 {
			want.include(key, false)
		}
	}
	if _, _, recorded := index.Stats(); recorded != maxFacts/2+1 {
		t.Fatalf("overflow recorded %d facts", recorded)
	}
	if !bytes.Equal(index.Encode(), want.Encode()) {
		t.Fatal("overflow retained the wrong subset")
	}
}

func TestOverflowIndependentOfScheduling(t *testing.T) {
	// Two successive overflows. Shift the sequence by a byte as well to
	// force the first eight filters to retain every key.
	for _, offset := range []int{0, 1} {
		const count = 2*maxFacts + 1
		keys := make([]digest, count)
		want := New(nil)
		for i := range keys {
			binary.LittleEndian.PutUint64(keys[i][offset:], uint64(i))
			if i%4 == 0 {
				want.include(keys[i], false)
			}
		}
		prior := New(nil)
		for _, i := range []int{1, 2, 4} {
			prior.include(keys[i], false)
		}
		prior.include(digest{255, 255, 255}, false) // never observed
		for _, order := range []string{"forward", "reverse", "concurrent"} {
			index := New(prior.Encode())
			visit := func(i int) {
				key := keys[i]
				if _, hit := index.previous[key]; hit {
					index.include(key, true)
					index.include(key, true)
				}
				index.include(key, false)
			}
			switch order {
			case "forward":
				for i := range keys {
					visit(i)
				}
			case "reverse":
				for i := range keys {
					visit(count - 1 - i)
				}
			case "concurrent":
				var workers sync.WaitGroup
				for start := range 4 {
					workers.Go(func() {
						for i := start; i < count; i += 4 {
							visit(i)
						}
					})
				}
				workers.Wait()
			}
			if available, reused, recorded := index.Stats(); available != 4 || reused != 3 || recorded != count/4+1 {
				t.Fatalf("%s offset %d: previous=%d, reused=%d, recorded=%d", order, offset, available, reused, recorded)
			}
			if !bytes.Equal(index.Encode(), want.Encode()) {
				t.Fatalf("%s offset %d: retained a scheduling-dependent subset", order, offset)
			}
		}
	}
}

func TestRepeatedPriorDigestCountsOnce(t *testing.T) {
	first, last := digest{1}, digest{2}
	encoded := append(first[:], first[:]...)
	encoded = append(encoded, last[:]...)
	index := New(encoded)
	for range 2 {
		index.include(first, true)
		index.include(last, true)
	}
	if previous, reused, recorded := index.Stats(); previous != 2 || reused != 2 || recorded != 2 {
		t.Fatalf("previous=%d reused=%d recorded=%d", previous, reused, recorded)
	}
}
