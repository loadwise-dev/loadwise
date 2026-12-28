package syntaxops

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestCacheSeparatesTextOverrides(t *testing.T) {
	dir := filepath.ToSlash(t.TempDir())
	file := dir + "/index.ts"
	const original = "export const value = 1"
	if err := os.WriteFile(file, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	options := ast.SourceFileParseOptions{FileName: file, Path: tspath.Path(file)}
	var cache sourceCache
	disk := newDiskFS()
	get := func(files map[string]*string) *ast.SourceFile {
		return newHost(newOverlayFS(disk, files), dir, &cache).GetSourceFile(options)
	}
	first := get(nil)
	if first == nil || first.Text() != original {
		t.Fatal("failed to load original file")
	}
	for _, text := range []string{"", "export const value = 2", "export const value = 3"} {
		override := get(map[string]*string{file: &text})
		copyText := strings.Clone(text)
		if override == nil || override.Text() != text || get(map[string]*string{file: &copyText}) != override {
			t.Errorf("wrong source for %q", text)
		}
	}
	if get(map[string]*string{file: nil}) != nil || get(nil) != first {
		t.Fatal("override or removal changed disk cache")
	}
}

func BenchmarkCachedSource(b *testing.B) {
	dir := filepath.ToSlash(b.TempDir())
	file := dir + "/index.ts"
	if err := os.WriteFile(file, []byte("//"+strings.Repeat("x", 256<<10)), 0600); err != nil {
		b.Fatal(err)
	}
	options := ast.SourceFileParseOptions{FileName: file, Path: tspath.Path(file)}
	host := newHost(newOverlayFS(newDiskFS(), nil), dir, &sourceCache{})
	first := host.GetSourceFile(options)
	if first == nil {
		b.Fatal("no source")
	}
	for b.Loop() {
		if host.GetSourceFile(options) != first {
			b.Fatal("cache miss")
		}
	}
}

func BenchmarkTinySyntaxSession(b *testing.B) {
	body := fmt.Sprintf(`{"version":%d,"scans":[{"kind":"syntax","payload":{"ops":[{"op":"scopes","file":"a.ts","text":"const x = 1;"}]}}]}`, protocol.Version)
	frames := strings.Repeat(fmt.Sprintf("%d\n%s", len(body), body), 20)
	for b.Loop() {
		if err := engine.Serve(strings.NewReader(frames), io.Discard); err != nil {
			b.Fatal(err)
		}
	}
}
