package engine

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysismodule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func TestImmutableReadsMatchRawBytes(t *testing.T) {
	for name, raw := range map[string]string{
		"empty": "", "plain": "const greeting = 'أهلا';\r\n", "marked": "\uFEFFx",
		"truncated": "a\xe2\x82", "little": "\xff\xfex\x00", "big": "\xfe\xff\x00x",
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.ToSlash(t.TempDir())
			file := root + "/source.ts"
			if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			session := NewSession()
			session.SetOmitInputs(true)
			if text, ok := session.ReadRawUTF8(file); !ok || text != system.DecodeUTF8([]byte(raw)) {
				t.Fatalf("raw read returned %q, %v", text, ok)
			}
			files := &kindFS{scanFS: session.fs.sibling()}
			files.watch = &inputWatch{}
			targets := []string{"source.ts", "missing.ts"}
			got := analysismodule.ReadSourceFiles(files, root, targets)
			want := analysismodule.ReadSourceFiles(session.fs, root, targets)
			if !reflect.DeepEqual(got, want) || got[0].Size == nil || *got[0].Size != len(raw) {
				t.Fatalf("source metadata or text differs for %q", raw)
			}
			if _, found := files.watch.files.Load(file); !found {
				t.Fatalf("cached source missing from watched inputs: %s", file)
			}
		})
	}
}

func BenchmarkImmutableReads(b *testing.B) {
	root := filepath.ToSlash(b.TempDir())
	file := root + "/source.ts"
	source := strings.Repeat("export const value = 'example';\n", 2048)
	if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
		b.Fatal(err)
	}
	session := NewSession()
	session.SetOmitInputs(true)
	if _, ok := session.ReadFile(file); !ok {
		b.Fatal("cannot prime source cache")
	}
	b.Run("Session", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			session.ReadRawUTF8(file)
		}
	})
	b.Run("Maintainability", func(b *testing.B) {
		files := &kindFS{scanFS: session.fs.sibling()}
		targets := []string{"source.ts"}
		b.ReportAllocs()
		for b.Loop() {
			analysismodule.ReadSourceFiles(files, root, targets)
		}
	})
}
