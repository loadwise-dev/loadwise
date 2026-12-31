package plan

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// A `.h` file may hold C, C++ or Objective-C, which only its content tells.
const (
	cPlusPlusHeader = "C++"
	// unreadHeader is a language the scan does not read, as that of a `.m` file.
	unreadHeader = ""
)

// headerSyntax is what only one language writes: a word every use of it holds, and the use itself. Looking for the
// word first spares almost every C header the slower match.
type headerSyntax []struct {
	word   string
	syntax *regexp.Regexp
}

func (markers headerSyntax) in(code []byte) bool {
	return slices.ContainsFunc(markers, func(marker struct {
		word   string
		syntax *regexp.Regexp
	}) bool {
		return bytes.Contains(code, []byte(marker.word)) && marker.syntax.Match(code)
	})
}

var objectiveCSyntax = headerSyntax{
	{"@", regexp.MustCompile(`@(?:interface|protocol|class|import)\b`)},
	{"NS_ASSUME_NONNULL_BEGIN", regexp.MustCompile(`\bNS_ASSUME_NONNULL_BEGIN\b`)},
	{"import", regexp.MustCompile(`(?m)^[ \t]*#[ \t]*import\b`)},
}

// cPlusPlusSyntax is syntax C does not have. C may name a variable `class` or `namespace`, so each keyword has to
// head a declaration.
var cPlusPlusSyntax = headerSyntax{
	{"template", regexp.MustCompile(`\btemplate\s*<`)},
	{"std::", regexp.MustCompile(`\bstd::`)},
	{"using", regexp.MustCompile(`(?m)\busing\s+namespace\b|^[ \t]*using[ \t]+[A-Za-z_]\w*[ \t]*=`)},
	{"namespace", regexp.MustCompile(`(?m)^[ \t]*(?:inline[ \t]+)?namespace(?:[ \t]+[A-Za-z_][\w:]*)?\s*\{`)},
	{"class", regexp.MustCompile(`(?m)^[ \t]*class(?:[ \t]+[A-Za-z_]\w*)+\s*(?:\{|:[^:])`)},
	{"public", regexp.MustCompile(`(?m)^[ \t]*public[ \t]*:[ \t]*\r?$`)},
	{"private", regexp.MustCompile(`(?m)^[ \t]*private[ \t]*:[ \t]*\r?$`)},
	{"protected", regexp.MustCompile(`(?m)^[ \t]*protected[ \t]*:[ \t]*\r?$`)},
}

// cCode is source with each comment and each string or character literal replaced by a space.
func cCode(source []byte) []byte {
	code := make([]byte, 0, len(source))
	for index := 0; index < len(source); {
		length := commentOrLiteralLength(source[index:])
		if length == 0 {
			code = append(code, source[index])
			index++
			continue
		}
		code = append(code, ' ')
		index += length
	}
	return code
}

// commentOrLiteralLength is the length of the comment or literal text starts with, 0 when it starts with neither.
// A line comment leaves its line end, and a quote without a partner on its line is code.
func commentOrLiteralLength(text []byte) int {
	switch {
	case bytes.HasPrefix(text, []byte("//")):
		if end := bytes.IndexByte(text, '\n'); end >= 0 {
			return end
		}
		return len(text)
	case bytes.HasPrefix(text, []byte("/*")):
		if end := bytes.Index(text[2:], []byte("*/")); end >= 0 {
			return end + 4
		}
		return len(text)
	case text[0] == '"' || text[0] == '\'':
		for index := 1; index < len(text) && text[index] != '\n'; index++ {
			switch text[index] {
			case '\\':
				index++
			case text[0]:
				return index + 1
			}
		}
	}
	return 0
}

// headerLanguage is the language of a `.h` file's text, false for plain C. Objective-C wins over C++, as
// Objective-C++ is no more readable than Objective-C.
func headerLanguage(source []byte) (string, bool) {
	if !objectiveCSyntax.in(source) && !cPlusPlusSyntax.in(source) {
		return "", false
	}
	code := cCode(source)
	switch {
	case objectiveCSyntax.in(code):
		return unreadHeader, true
	case cPlusPlusSyntax.in(code):
		return cPlusPlusHeader, true
	}
	return "", false
}

// headerLanguages are the `.h` files among files that hold another language than C. One that cannot be read stays C,
// for the scan to report.
func headerLanguages(root string, files []string) map[string]string {
	headers := slices.DeleteFunc(slices.Clone(files), func(file string) bool {
		return !strings.EqualFold(jskit.NodeExtname(file), ".h")
	})
	languages := map[string]string{}
	var mutex sync.Mutex
	prefetch(headers, func(file string) {
		source, err := observed.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			return
		}
		if language, other := headerLanguage(source); other {
			mutex.Lock()
			defer mutex.Unlock()
			languages[file] = language
		}
	})
	return languages
}
