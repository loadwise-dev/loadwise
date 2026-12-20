package secexposure

import (
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// The TypeScript definition, kept to check NameWords against.
var nameWordSeparatorsForTest = jsre.MustCompile(`[^A-Za-z0-9]+|(?<=[a-z0-9])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])`, "")

func nameWordsByPattern(name string) []string {
	words := []string{}
	for _, word := range nameWordSeparatorsForTest.Split(name) {
		if word != "" {
			words = append(words, jskit.ToLowerCase(word))
		}
	}
	return words
}

func TestNameWordsMatchesThePattern(test *testing.T) {
	names := []string{"", "a", "A", "_", "__", "userPassword", "JWT_SECRET", "OTPCode", "ABCDef", "aB", "Ab", "AB", "a1B",
		"1A", "A1", "ABc", "AbC", "aBC", "aBCd", "x-Y", "café_Secret", "ÉCOLE", "naïveSecret", "😀Token", "a\u2028B",
		"\xffApiKey", "ApiKEYValue", "HTTPServer2FA", "my  word", "-lead", "trail-", "IOStream", "getHTTPResponseCode"}
	pieces := []string{"a", "b", "z", "A", "B", "Z", "0", "9", "_", "-", " ", ".", "$", "é", "É", "😀", "\xff", "Secret",
		"API", "key", "ID", "Url", "x2", "TOKEN"}
	random := rand.New(rand.NewPCG(3, 5))
	for range 200_000 {
		var name strings.Builder
		for range random.IntN(10) {
			name.WriteString(pieces[random.IntN(len(pieces))])
		}
		names = append(names, name.String())
	}
	names = append(names, corpusNames(test)...)
	for _, name := range names {
		// jsre.Split cuts invalid UTF-8 at rune offsets taken for byte offsets; JavaScript never sees such text.
		if !utf8.ValidString(name) {
			continue
		}
		if got, want := NameWords(name), nameWordsByPattern(name); !reflect.DeepEqual(got, want) {
			test.Fatalf("NameWords(%q) = %q, the pattern gives %q", name, got, want)
		}
	}
	// A JavaScript string holds U+FFFD where the file had an invalid byte, which separates words.
	if got := NameWords("\xffApiKey"); !reflect.DeepEqual(got, []string{"api", "key"}) {
		test.Errorf("NameWords on invalid UTF-8 = %q", got)
	}
}

var corpusName = regexp.MustCompile(`[A-Za-z_$][A-Za-z0-9_$]*|'[^'\n]{1,60}'|"[^"\n]{1,60}"`)

// corpusNames are the identifiers and short string literals of the folders in LOADWISE_JSRE_CORPUS, when it is set.
func corpusNames(test *testing.T) []string {
	seen := map[string]bool{}
	var names []string
	for _, root := range filepath.SplitList(os.Getenv("LOADWISE_JSRE_CORPUS")) {
		files := 0
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return nil
			case files >= 300:
				return fs.SkipAll
			case entry.IsDir() && (entry.Name() == "node_modules" || entry.Name() == ".git"):
				return filepath.SkipDir
			case entry.IsDir() || !strings.Contains(".ts.tsx.js.jsx.mjs", filepath.Ext(path)) || filepath.Ext(path) == "":
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			files++
			for _, name := range corpusName.FindAllString(string(data), -1) {
				name = strings.Trim(name, `'"`)
				if !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
			return nil
		})
		if files == 0 {
			test.Fatalf("LOADWISE_JSRE_CORPUS folder %s has no source files", root)
		}
	}
	test.Logf("%d distinct corpus names", len(names))
	return names
}
