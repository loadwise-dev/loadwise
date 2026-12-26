package syntaxops

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/cachedvfs"
)

// Programs over the disk with some files replaced or removed, sharing parsed files between them.

// diskFS reads each file once: the files do not change while a run lasts.
type diskFS struct {
	vfs.FS
	texts sync.Map // path -> *string, nil for a file that cannot be read
}

func newDiskFS() *diskFS {
	return &diskFS{FS: bundled.WrapFS(cachedvfs.From(observed.FS()))}
}

func (disk *diskFS) ReadFile(path string) (string, bool) {
	text, cached := disk.texts.Load(path)
	if !cached {
		var read *string
		if content, ok := disk.FS.ReadFile(path); ok {
			read = &content
		}
		text, _ = disk.texts.LoadOrStore(path, read)
	}
	if content := text.(*string); content != nil {
		return *content, true
	}
	return "", false
}

// overlayFS shows the disk with the overrides applied; a nil override is a file that does not exist.
type overlayFS struct {
	vfs.FS
	files       map[tspath.Path]*string
	directories map[tspath.Path]bool
}

func newOverlayFS(disk *diskFS, overrides map[string]*string) *overlayFS {
	overlay := &overlayFS{FS: disk, files: map[tspath.Path]*string{}, directories: map[tspath.Path]bool{}}
	for file, text := range overrides {
		overlay.files[overlay.key(file)] = text
		// Module resolution probes the parent directory before asking whether an import exists.
		if text == nil {
			continue
		}
		for parent := tspath.GetDirectoryPath(file); ; parent = tspath.GetDirectoryPath(parent) {
			key := overlay.key(parent)
			if overlay.directories[key] || parent == tspath.GetDirectoryPath(parent) {
				break
			}
			overlay.directories[key] = true
		}
	}
	return overlay
}

func (overlay *overlayFS) key(path string) tspath.Path {
	return tspath.ToPath(path, "", overlay.FS.UseCaseSensitiveFileNames())
}

func (overlay *overlayFS) FileExists(path string) bool {
	if text, overridden := overlay.files[overlay.key(path)]; overridden {
		return text != nil
	}
	return overlay.FS.FileExists(path)
}

func (overlay *overlayFS) ReadFile(path string) (string, bool) {
	text, exists, _ := overlay.readSource(path)
	return text, exists
}

func (overlay *overlayFS) readSource(path string) (text string, exists bool, overridden bool) {
	if text, overridden := overlay.files[overlay.key(path)]; overridden {
		if text == nil {
			return "", false, true
		}
		return *text, true, true
	}
	text, exists = overlay.FS.ReadFile(path)
	return text, exists, false
}

func (overlay *overlayFS) DirectoryExists(path string) bool {
	return overlay.directories[overlay.key(path)] || overlay.FS.DirectoryExists(path)
}

type parsedKey struct {
	options    ast.SourceFileParseOptions
	override   string
	overridden bool
}

// sourceCache shares a parsed, and so bound, file between the programs that see the same text under the same name.
type sourceCache struct{ files sync.Map } // parsedKey -> *ast.SourceFile

type host struct {
	fs               *overlayFS
	currentDirectory string
	sources          *sourceCache
}

func newHost(fileSystem *overlayFS, currentDirectory string, sources *sourceCache) *host {
	return &host{fs: fileSystem, currentDirectory: currentDirectory, sources: sources}
}

func (h *host) FS() vfs.FS                         { return h.fs }
func (h *host) DefaultLibraryPath() string         { return bundled.LibPath() }
func (h *host) GetCurrentDirectory() string        { return h.currentDirectory }
func (h *host) Trace(*diagnostics.Message, ...any) {}

func (h *host) GetSourceFile(options ast.SourceFileParseOptions) *ast.SourceFile {
	text, ok, overridden := h.fs.readSource(options.FileName)
	if !ok {
		return nil
	}
	// The disk view is immutable for this run. Only editor overrides can have
	// multiple texts for one path, including an explicitly empty replacement.
	key := parsedKey{options: options, overridden: overridden}
	if overridden {
		key.override = text
	}
	if source, cached := h.sources.files.Load(key); cached {
		return source.(*ast.SourceFile)
	}
	source := parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(options.FileName))
	stored, _ := h.sources.files.LoadOrStore(key, source)
	return stored.(*ast.SourceFile)
}

func (h *host) GetResolvedProjectReference(string, tspath.Path) *tsoptions.ParsedCommandLine {
	return nil
}

func newProgram(config *tsoptions.ParsedCommandLine, programHost *host) *compiler.Program {
	checkers := 1
	config.ParsedConfig.CompilerOptions.Checkers = &checkers
	return compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: programHost, SingleThreaded: core.TSFalse})
}
