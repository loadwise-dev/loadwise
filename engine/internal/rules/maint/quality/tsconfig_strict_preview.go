// Port of strictnessPreview of lib/maintainability/quality/tsconfig-strict.ts.
package quality

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	configHeaderLength = 2048
	// Count reads and bytes across config discovery and both preview checks, including repeated reads.
	maxPreviewFiles = 1024
	maxPreviewBytes = 16 * 1024 * 1024
	maxExampleCodes = 3
)

var (
	// generatedHeader is GENERATED_HEADER of tsconfig-strict.ts; type-escape-hatches.ts has another one of that name.
	generatedHeader  = jsre.MustCompile(`(?:\/\/|\/\*|^[^\S\r\n\u2028\u2029]*\*)\s*(?:@generated\b|(?:(?:this file (?:is|was)|automatically|auto[- ]?)\s*)?generated\b|do not edit\b)`, "im")
	typescriptSource = jsre.MustCompile(`(?<!\.d)\.[cm]?tsx?$`, "i")
)

// Preview is a proposed `strict: true`: the byte range of the `false` in the config and what typechecking says.
type Preview struct {
	Start, End int
	Note       string
}

// StrictnessPreview typechecks the project of the tsconfig file (its text without a byte order mark) as it is and
// with `strict` on, for the finding at line and column. False when nothing can be proposed.
func StrictnessPreview(root string, file string, text string, line float64, column float64) (Preview, bool) {
	disk := bundled.WrapFS(osvfs.FS())
	absolute := virtualPath(file)
	root = virtualPath(root)
	header := jskit.Slice(text, 0, min(configHeaderLength, jskit.Length(text)))
	if !isProductionTsconfig(disk, root, relativeTo(root, absolute)) || generatedHeader.Test(header) {
		return Preview{}, false
	}
	sourceFile := parseJSONText(absolute, text)
	options := compilerOptionsOf(sourceFile, true)
	if options == nil {
		return Preview{}, false
	}
	strict := objectProperties(options, "strict")
	if len(strict) != 1 || !isFalse(strict[0]) {
		return Preview{}, false
	}
	row, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, strict[0]))
	if line != float64(row+1) || column != float64(int(character)+1) {
		return Preview{}, false
	}
	inputs := newPreviewInputs(disk, root)
	if isSharedConfig(inputs, root, absolute) || !inputs.complete {
		return Preview{}, false
	}
	initializer := strict[0].Initializer()
	start, end := tsx.Start(sourceFile, initializer), initializer.End()
	before, ok := typecheckConfig(absolute, text, inputs)
	if !ok {
		return Preview{}, false
	}
	after, ok := typecheckConfig(absolute, text[:start]+"true"+text[end:], inputs)
	if !ok {
		return Preview{}, false
	}
	// Compiler messages can include local paths or source values from outside the scan inventory.
	var codes []string
	for _, diagnostic := range after[:min(len(after), maxExampleCodes)] {
		codes = append(codes, "TS"+strconv.Itoa(int(diagnostic.Code())))
	}
	note := "Typecheck with TypeScript " + core.Version() + " (no files emitted): " + strconv.Itoa(len(before)) +
		" before, " + strconv.Itoa(len(after)) + " after."
	if len(codes) > 0 {
		note += "\nExample diagnostic codes include " + strings.Join(codes, ", ") + "."
	}
	return Preview{Start: start, End: end, Note: note}, true
}

// relativeTo is path.relative for a file below root.
func relativeTo(root string, file string) string {
	return tspath.GetRelativePathFromDirectory(root, file, tspath.ComparePathsOptions{CurrentDirectory: root,
		UseCaseSensitiveFileNames: osvfs.FS().UseCaseSensitiveFileNames()})
}

func samePath(fileSystem vfs.FS, left string, right string) bool {
	return caseKey(fileSystem, left) == caseKey(fileSystem, right)
}

// previewInputs is the disk the preview may read: files of the project and the compiler's libraries, within the
// limits. complete turns false, for good, at the first read outside them.
type previewInputs struct {
	vfs.FS
	project              string
	filesLeft, bytesLeft int
	complete             bool
}

func newPreviewInputs(disk vfs.FS, root string) *previewInputs {
	return &previewInputs{FS: disk, project: disk.Realpath(root), filesLeft: maxPreviewFiles,
		bytesLeft: maxPreviewBytes, complete: true}
}

func (inputs *previewInputs) ReadFile(filename string) (string, bool) {
	if !inputs.complete {
		return "", false
	}
	info := inputs.FS.Stat(filename)
	if info == nil {
		return "", false
	}
	real := inputs.FS.Realpath(filename)
	if info.IsDir() || (!bundled.IsBundled(real) && !system.IsPathInside(inputs.project, real)) ||
		inputs.filesLeft < 1 || info.Size() > int64(inputs.bytesLeft) {
		inputs.complete = false
		return "", false
	}
	inputs.filesLeft--
	inputs.bytesLeft -= int(info.Size())
	return inputs.FS.ReadFile(real)
}

// editedConfig is the preview's disk with the previewed config holding text.
type editedConfig struct {
	*previewInputs
	file, text string
}

func (edited editedConfig) ReadFile(filename string) (string, bool) {
	if samePath(edited.FS, filename, edited.file) {
		return edited.text, true
	}
	return edited.previewInputs.ReadFile(filename)
}

// isJsconfigName matches `jsconfig.json` as the file system compares names.
func isJsconfigName(fileSystem vfs.FS, name string) bool {
	if fileSystem.UseCaseSensitiveFileNames() {
		return name == "jsconfig.json"
	}
	return strings.EqualFold(name, "jsconfig.json")
}

// isSharedConfig says whether another config of the project extends the file.
func isSharedConfig(inputs *previewInputs, root string, file string) bool {
	configs := readConfigDirectory(inputs.FS, root, func(name string) bool {
		return isTsconfigName(inputs.FS, name) || isJsconfigName(inputs.FS, name)
	})
	return slices.ContainsFunc(configs, func(config string) bool {
		if samePath(inputs.FS, config, file) {
			return false
		}
		return slices.ContainsFunc(extendsOf(inputs, config), func(parent string) bool {
			// TypeScript normalizes separators in extends before resolving the config, including on POSIX.
			normalized := system.NormalizeSlashes(parent)
			if !strings.HasPrefix(normalized, ".") && !isAbsolutePath(normalized) {
				return false
			}
			target := tspath.ResolvePath(tspath.GetDirectoryPath(config), normalized)
			return samePath(inputs.FS, target, file) || samePath(inputs.FS, target+".json", file)
		})
	})
}

// extendsOf are the `extends` names of a config, read as ts.readConfigFile reads it.
func extendsOf(inputs *previewInputs, config string) []string {
	text, ok := inputs.ReadFile(config)
	if !ok {
		return nil
	}
	parsed, _ := tsoptions.ParseConfigFileTextToJson(config, tspath.Path(config), text)
	contents, ok := parsed.(*collections.OrderedMap[string, any])
	if !ok {
		return nil
	}
	switch parents := contents.GetOrZero("extends").(type) {
	case string:
		return []string{parents}
	case []any:
		var names []string
		for _, parent := range parents {
			if name, isString := parent.(string); isString {
				names = append(names, name)
			}
		}
		return names
	}
	return nil
}

type configHost struct {
	fs        vfs.FS
	directory string
}

func (host configHost) FS() vfs.FS                  { return host.fs }
func (host configHost) GetCurrentDirectory() string { return host.directory }

// typecheckConfig is the error diagnostics of the project the config selects with its text replaced; false when the
// preview cannot typecheck it completely and safely.
func typecheckConfig(file string, text string, inputs *previewInputs) ([]*ast.Diagnostic, bool) {
	directory := tspath.GetDirectoryPath(file)
	edited := editedConfig{previewInputs: inputs, file: file, text: text}
	parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(file, &core.CompilerOptions{}, nil,
		configHost{fs: edited, directory: directory}, nil)
	if !inputs.complete || parsed == nil || len(parsed.Errors) > 0 || parsed.CompilerOptions().NoCheck.IsTrue() ||
		len(parsed.ProjectReferences()) > 0 || readsDefaultES5Library(parsed.CompilerOptions()) || len(parsed.FileNames()) > maxPreviewFiles ||
		!slices.ContainsFunc(parsed.FileNames(), typescriptSource.Test) {
		return nil, false
	}
	// One checker and one thread, so the diagnostics and the reads counted are the same every time.
	checkers := 1
	parsed.ParsedConfig.CompilerOptions.Checkers = &checkers
	host := compiler.NewCompilerHost(directory, inputs, bundled.LibPath(), nil, nil)
	program := compiler.NewProgram(compiler.ProgramOptions{Config: parsed, Host: host, SingleThreaded: core.TSTrue})
	if !inputs.complete {
		return nil, false
	}
	return preEmitErrors(program), true
}

// readsDefaultES5Library says whether TypeScript 6 would read lib.d.ts, which previewInputs refuses: its name is not
// one of a library file, so an ES5 target without `lib` gets no preview.
func readsDefaultES5Library(options *core.CompilerOptions) bool {
	return options.Lib == nil && options.Target != core.ScriptTargetNone && options.Target <= core.ScriptTargetES5
}

// preEmitErrors are the errors of ts.getPreEmitDiagnostics, which needs no emit and no plugin.
func preEmitErrors(program *compiler.Program) []*ast.Diagnostic {
	ctx := context.Background()
	all := slices.Concat(program.GetConfigFileParsingDiagnostics(), program.GetProgramDiagnostics(),
		program.GetSyntacticDiagnostics(ctx, nil), program.GetGlobalDiagnostics(ctx))
	all = append(all, program.GetSemanticDiagnostics(ctx, nil)...)
	if program.Options().GetEmitDeclarations() {
		all = append(all, program.GetDeclarationDiagnostics(ctx, nil)...)
	}
	return slices.DeleteFunc(compiler.SortAndDeduplicateDiagnostics(all), func(diagnostic *ast.Diagnostic) bool {
		return diagnostic.Category() != diagnostics.CategoryError
	})
}
