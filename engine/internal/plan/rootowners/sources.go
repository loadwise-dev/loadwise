package rootowners

import (
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// isJavaScriptFile is /\.[cm]?jsx?$/i.
func isJavaScriptFile(file string) bool {
	lower := asciiLowerSuffix(file, 6)
	for _, extension := range []string{".js", ".jsx", ".cjs", ".mjs", ".cjsx", ".mjsx"} {
		if strings.HasSuffix(lower, extension) {
			return true
		}
	}
	return false
}

// isModuleFile is /\.[cm][jt]s$/i: these extensions always make a module, whatever the file contains.
func isModuleFile(file string) bool {
	lower := asciiLowerSuffix(file, 4)
	return lower == ".cjs" || lower == ".mjs" || lower == ".cts" || lower == ".mts"
}

// asciiLowerSuffix lower-cases the last n bytes of text, ASCII letters only, as a JavaScript /i pattern compares them.
func asciiLowerSuffix(text string, n int) string {
	suffix := []byte(text[max(0, len(text)-n):])
	for index, character := range suffix {
		if 'A' <= character && character <= 'Z' {
			suffix[index] = character + 'a' - 'A'
		}
	}
	return string(suffix)
}

func isModuleText(file, text string) bool {
	return isModuleFile(file) || hasModuleSyntax(text) || (isJavaScriptFile(file) && hasCommonJsSyntax(text))
}

// isNativeAbsolute is path.isAbsolute of node:path.
func isNativeAbsolute(specifier string) bool {
	if strings.HasPrefix(specifier, "/") {
		return true
	}
	if runtime.GOOS != "windows" {
		return false
	}
	if strings.HasPrefix(specifier, `\`) {
		return true
	}
	if len(specifier) < 3 || specifier[1] != ':' || (specifier[2] != '/' && specifier[2] != '\\') {
		return false
	}
	letter := specifier[0] | 0x20
	return 'a' <= letter && letter <= 'z'
}

// sources answers globalsReader and bareImportsReader of root-owners.ts over the planner's reader, once per file.
type sources struct {
	read    func(file string) (string, bool)
	globals map[string]bool
	imports map[string][]string
}

func newSources(read func(file string) (string, bool)) *sources {
	return &sources{read: read, globals: map[string]bool{}, imports: map[string][]string{}}
}

// changesGlobals reads a root's text to tell whether it changes the globals of its program; an unreadable root counts
// as one.
func (s *sources) changesGlobals(file string) bool {
	changes, found := s.globals[file]
	if !found {
		text, ok := s.read(file)
		changes = !ok || declaresGlobals(text) || !isModuleText(file, text)
		s.globals[file] = changes
	}
	return changes
}

// bareImports lists the module names a root imports other than by a relative or absolute path.
func (s *sources) bareImports(file string) []string {
	specifiers, found := s.imports[file]
	if !found {
		text, _ := s.read(file)
		for _, specifier := range importedModules(text) {
			if !tspath.PathIsRelative(specifier) && !isNativeAbsolute(specifier) {
				specifiers = append(specifiers, specifier)
			}
		}
		s.imports[file] = specifiers
	}
	return specifiers
}
