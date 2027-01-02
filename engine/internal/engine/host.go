package engine

import (
	"iter"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// parseKey identifies a parsed file. The scan reads each path once, so the text is implied by the path; the remaining
// fields are everything typescript-go's parser takes from the program.
type parseKey struct {
	options    ast.SourceFileParseOptions
	scriptKind core.ScriptKind
}

type parseEntry struct {
	once  sync.Once
	file  *ast.SourceFile
	ready atomic.Bool
}

// sharedParses holds one syntax tree per (path, parse options) for every program of the scan. typescript-go binds a
// source file at most once, so the programs share the bound tree as well. Rules must treat trees as read-only.
type sharedParses struct {
	entries   sync.Map // parseKey -> *parseEntry
	held      sync.Map // token -> heldPolyglot; see Session.HoldPolyglot
	requests  atomic.Int64
	parsed    atomic.Int64
	functions *functioncache.Index
}

func (s *sharedParses) get(options ast.SourceFileParseOptions, text string, scriptKind core.ScriptKind) *ast.SourceFile {
	s.requests.Add(1)
	if options.ExternalModuleIndicatorOptions != (ast.ExternalModuleIndicatorOptions{}) {
		// The module indicator options only decide the indicator of a file without imports or exports (ast's
		// getExternalModuleIndicator): a file the default options already find to be a module parses to the same tree
		// under every option, so programs compiled with react-jsx or forced module detection share the tree that the
		// maintainability scan and the other programs parse instead of parsing the file again.
		defaultOptions := options
		defaultOptions.ExternalModuleIndicatorOptions = ast.ExternalModuleIndicatorOptions{}
		if file := s.parse(defaultOptions, text, scriptKind); defaultIndicatorApplies(file, options.ExternalModuleIndicatorOptions) {
			return file
		}
	}
	return s.parse(options, text, scriptKind)
}

// defaultIndicatorApplies follows ast.getExternalModuleIndicator without changing the shared tree.
func defaultIndicatorApplies(file *ast.SourceFile, options ast.ExternalModuleIndicatorOptions) bool {
	// A nil tree is a parse that panicked: the caller parses with its own options and meets the panic itself.
	if file == nil {
		return false
	}
	if file.ExternalModuleIndicator != nil || file.IsDeclarationFile || file.ScriptKind == core.ScriptKindJSON {
		return true
	}
	// React's automatic runtime needs a JSX tag. Use the parsed variant (a .ts file may have
	// recovered as TSX) and immutable source text while another program may be binding the tree.
	return options.JSX && !options.Force &&
		(file.LanguageVariant != core.LanguageVariantJSX || !strings.Contains(file.Text(), "<"))
}

func (s *sharedParses) parse(options ast.SourceFileParseOptions, text string, scriptKind core.ScriptKind) *ast.SourceFile {
	key := parseKey{options, scriptKind}
	loaded, found := s.entries.Load(key)
	if !found {
		loaded, _ = s.entries.LoadOrStore(key, &parseEntry{})
	}
	entry := loaded.(*parseEntry)
	entry.once.Do(func() {
		s.parsed.Add(1)
		entry.file = parseScanSource(options, text, scriptKind)
		entry.ready.Store(true)
	})
	return entry.file
}

// A .ts reference or example may contain JSX. Keep the original diagnostics unless TSX accounts for every error.
func parseScanSource(options ast.SourceFileParseOptions, text string, kind core.ScriptKind) *ast.SourceFile {
	file := parser.ParseSourceFile(options, text, kind)
	if len(file.Diagnostics()) == 0 || kind != core.ScriptKindTS || file.IsDeclarationFile || !strings.HasSuffix(options.FileName, ".ts") {
		return file
	}
	// A self-closing JSX tag may have whitespace between the slash and the closing angle.
	if !strings.Contains(text, "<") || !strings.Contains(text, "/") {
		return file
	}
	retry := parser.ParseSourceFile(options, text, core.ScriptKindTSX)
	if len(retry.Diagnostics()) == 0 && retry.AsNode().SubtreeFacts()&ast.SubtreeContainsJsx != 0 {
		return retry
	}
	return file
}

func scannedAsTSX(file *ast.SourceFile) bool {
	return file != nil && file.ScriptKind == core.ScriptKindTSX && strings.HasSuffix(file.FileName(), ".ts")
}

// TSXNotePrefix identifies the same parse warning across checker reports.
const TSXNotePrefix = "Note: Scanned as TSX: "

func tsxNote(name string) string {
	return system.TerminalSafe(TSXNotePrefix + name + " contains JSX and did not parse as .ts. Use a .tsx extension for JSX.")
}

func (s *sharedParses) lookup(options ast.SourceFileParseOptions, scriptKind core.ScriptKind) *ast.SourceFile {
	loaded, ok := s.entries.Load(parseKey{options, scriptKind})
	if !ok {
		return nil
	}
	entry := loaded.(*parseEntry)
	if !entry.ready.Load() {
		return nil
	}
	return entry.file
}

// programHost is the compiler host of one planned program.
type programHost struct {
	currentDirectory  string
	fs                *jobFS
	libPath           string
	parses            *sharedParses
	workspacePackages map[string]string
	workspaceEntries  *workspaceEntries
	configuredPaths   *collections.OrderedMap[string, []string]
	virtualParses     map[string]*ast.SourceFile
	listed            listedNames
	references        sync.Map // tspath.Path -> *tsoptions.ParsedCommandLine
}

var (
	_ compiler.CompilerHost         = (*programHost)(nil)
	_ compiler.UnresolvedModuleHost = (*programHost)(nil)
)

func (h *programHost) FS() vfs.FS                             { return h.fs }
func (h *programHost) DefaultLibraryPath() string             { return h.libPath }
func (h *programHost) GetCurrentDirectory() string            { return h.currentDirectory }
func (h *programHost) Trace(_ *diagnostics.Message, _ ...any) {}

// ConfiguredPathPatterns exposes inherited and local aliases before baseUrl gains a synthetic wildcard.
func (h *programHost) ConfiguredPathPatterns() iter.Seq[string] {
	return h.configuredPaths.Keys()
}

func (h *programHost) GetSourceFile(options ast.SourceFileParseOptions) *ast.SourceFile {
	// The path stays, so the program still finds the file under every spelling.
	if name := h.listed[options.Path]; name != "" {
		options.FileName = name
	}
	text, ok := h.fs.ReadFile(options.FileName)
	if !ok {
		return nil
	}
	scriptKind := core.GetScriptKindFromFileName(options.FileName)
	// A script block's text belongs to this job only, so its tree is not shared.
	if _, virtual := h.fs.virtualScript(options.FileName); virtual {
		return parser.ParseSourceFile(options, text, scriptKind)
	}
	return h.parses.get(options, text, scriptKind)
}

func (h *programHost) GetResolvedProjectReference(fileName string, path tspath.Path) *tsoptions.ParsedCommandLine {
	if known, ok := h.references.Load(path); ok {
		return known.(*tsoptions.ParsedCommandLine)
	}
	commandLine, _ := tsoptions.GetParsedCommandLineOfConfigFilePath(fileName, path, nil, nil, h, nil)
	stored, _ := h.references.LoadOrStore(path, commandLine)
	return stored.(*tsoptions.ParsedCommandLine)
}

// ResolveUnresolvedModule falls back to workspace sources: only bare specifiers of known workspace packages do, and
// only after standard resolution failed.
func (h *programHost) ResolveUnresolvedModule(moduleName string, _ string) string {
	if len(h.workspacePackages) == 0 || isRelativeOrAbsoluteSpecifier(moduleName) {
		return ""
	}
	name := packageNameOf(moduleName)
	directory, ok := h.workspacePackages[name]
	if !ok {
		return ""
	}
	subpath := ""
	if len(moduleName) > len(name) {
		subpath = moduleName[len(name)+1:]
	}
	return h.workspaceEntries.find(directory, subpath)
}
