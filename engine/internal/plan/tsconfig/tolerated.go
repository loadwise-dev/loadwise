package tsconfig

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A config written for a newer TypeScript than the pinned compiler must not stop a scan: a compiler option or
// option value the compiler does not know is replaced or ignored, and reported in Parsed.Ignored instead of Errors.
// The same goes for an option that belongs on the command line.

var yearLibraryPattern = regexp.MustCompile(`^es(\d{4})(\..+)?$`)

const latestLibrary = "esnext"

// IgnoredNote is the stderr note about one of Parsed.Ignored and the key that prints it once.
func IgnoredNote(diagnostic *Diagnostic) (key, line string) {
	text := DiagnosticText(diagnostic)
	return "ignored-option:" + text, "Note: " + text
}

// IsIgnoredNote reports a line IgnoredNote wrote.
func IsIgnoredNote(line string) bool {
	return strings.HasPrefix(line, "Note: ") &&
		(strings.Contains(line, "' for compiler option '") || strings.HasSuffix(line, " Ignored.") &&
			(strings.Contains(line, "Unknown compiler option '") || strings.Contains(line, "' can only be specified on command line.")))
}

// IgnoredBy are the Parsed.Ignored of a config on a compiler file system, for readers that parse with the compiler.
func IgnoredBy(config string, fileSystem vfs.FS, currentDirectory string) []*Diagnostic {
	parsed, err := Parse(filepath.FromSlash(config), optionsHost{fileSystem: fileSystem, currentDirectory: currentDirectory})
	if err != nil {
		return nil
	}
	return parsed.Ignored
}

// LostBasesBy are the configs, config or one it extends, that name a missing or circular base, for readers that
// parse with the compiler.
func LostBasesBy(config string, fileSystem vfs.FS, currentDirectory string) []BrokenConfig {
	parsed, err := Parse(filepath.FromSlash(config), optionsHost{fileSystem: fileSystem, currentDirectory: currentDirectory})
	if err != nil {
		return nil
	}
	var lost []BrokenConfig
	for _, diagnostic := range parsed.LostBases() {
		broken, _ := diagnostic.lostContent()
		lost = append(lost, broken)
	}
	return lost
}

// Tolerated reports a compiler diagnostic about an option or option value Loadwise ignores.
func Tolerated(diagnostic *ast.Diagnostic) bool {
	switch int(diagnostic.Code()) {
	case diagnosticUnknownCompilerOption.code, diagnosticUnknownCompilerOptionDidYou.code, diagnosticCommandLineOnly.code:
		return true
	case diagnosticArgumentMustBe.code:
		// Without a file it is not about a config's value.
		return diagnostic.File() != nil && len(diagnostic.MessageArgs()) > 0 &&
			isCompilerOption(strings.TrimPrefix(diagnostic.MessageArgs()[0], "--"))
	}
	return false
}

func isCompilerOption(name string) bool {
	return optionDeclarations().compilerOptions.elementOptions[name] != nil
}

// Tolerate drops the tolerated diagnostics from the compiler's parse of config and, when a target or lib value
// was one of them, gives the options the values Parse settles on.
func Tolerate(parsed *tsoptions.ParsedCommandLine, config string, fileSystem vfs.FS, currentDirectory string) {
	if parsed == nil || !slices.ContainsFunc(parsed.Errors, Tolerated) {
		return
	}
	valueReplaced := slices.ContainsFunc(parsed.Errors, func(diagnostic *ast.Diagnostic) bool {
		return Tolerated(diagnostic) && int(diagnostic.Code()) == diagnosticArgumentMustBe.code
	})
	parsed.Errors = slices.DeleteFunc(slices.Clone(parsed.Errors), Tolerated)
	if !valueReplaced {
		return
	}
	settled, err := Parse(config, optionsHost{fileSystem: fileSystem, currentDirectory: currentDirectory})
	if err != nil {
		return
	}
	applyTargetAndLib(parsed.ParsedConfig.CompilerOptions, settled.Options)
}

func applyTargetAndLib(options *core.CompilerOptions, settled *Object) {
	if target, ok := settled.Get("target"); ok {
		if number, isNumber := target.(float64); isNumber {
			options.Target = core.ScriptTarget(number)
		}
	} else {
		options.Target = core.ScriptTargetNone
	}
	value, _ := settled.Get("lib")
	values, ok := value.([]any)
	if !ok {
		options.Lib = nil
		return
	}
	options.Lib = make([]string, 0, len(values))
	for _, element := range values {
		if library, isString := element.(string); isString {
			options.Lib = append(options.Lib, library)
		}
	}
}

// optionsHost reads a config and what it extends from a compiler file system. It lists no directories, as only
// the options are wanted.
type optionsHost struct {
	fileSystem       vfs.FS
	currentDirectory string
}

func (host optionsHost) CurrentDirectory() string { return host.currentDirectory }
func (host optionsHost) UseCaseSensitiveFileNames() bool {
	return host.fileSystem.UseCaseSensitiveFileNames()
}
func (host optionsHost) FileExists(path string) bool {
	return host.fileSystem.FileExists(host.absolute(path))
}
func (host optionsHost) DirectoryExists(path string) bool {
	return host.fileSystem.DirectoryExists(host.absolute(path))
}
func (host optionsHost) ReadFile(path string) (string, bool) {
	return host.fileSystem.ReadFile(host.absolute(path))
}
func (host optionsHost) Realpath(path string) string {
	return host.fileSystem.Realpath(host.absolute(path))
}
func (host optionsHost) ReadDir(string) ([]DirEntry, error) { return nil, nil }

func (host optionsHost) absolute(path string) string {
	return tspath.GetNormalizedAbsolutePath(path, host.currentDirectory)
}

// ignoreOption records a compiler option that is unknown, or that only says how to run the compiler, such as `watch`.
func (parse *parser) ignoreOption(diagnostic *Diagnostic) {
	diagnostic.Text += " Ignored."
	parse.ignored = append(parse.ignored, diagnostic)
}

// substituteValue records an unknown value of a compiler option and returns what to use for it: the closest
// value the compiler has for a newer ECMAScript year, else nothing, which leaves the default.
func (parse *parser) substituteValue(option *optionDeclaration, text string, valueNode *jsonNode, file *sourceFile) any {
	replacement := newerYearReplacement(option, strings.ToLower(text))
	outcome := "Ignored."
	if replacement != "" {
		outcome = "Using '" + replacement + "' instead."
	}
	parse.ignored = append(parse.ignored, nodeDiagnostic(file, valueNode, diagnosticUnknownValue, text, option.Name, outcome))
	if replacement == "" {
		return Undefined
	}
	return option.enum[replacement]
}

// newerYearReplacement is "" when text is not an ECMAScript year or library part the compiler can stand in for.
func newerYearReplacement(option *optionDeclaration, text string) string {
	match := yearLibraryPattern.FindStringSubmatch(text)
	if match == nil || option.Name != "target" && option.Name != "lib" {
		return ""
	}
	year, _ := strconv.Atoi(match[1])
	part := match[2]
	if part == "" {
		if year > newestYear(option, "") {
			return latestLibrary
		}
		return ""
	}
	if _, found := option.enum[latestLibrary+part]; found {
		return latestLibrary + part
	}
	if newest := newestYear(option, part); newest > 0 {
		return "es" + strconv.Itoa(newest) + part
	}
	return ""
}

// newestYear is the newest ECMAScript year the option has with this part, 0 when it has none.
func newestYear(option *optionDeclaration, part string) int {
	newest := 0
	for value := range option.enum {
		if match := yearLibraryPattern.FindStringSubmatch(value); match != nil && match[2] == part {
			year, _ := strconv.Atoi(match[1])
			newest = max(newest, year)
		}
	}
	return newest
}
