package jsre_test

import (
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"

	// Every analyzer and every ported unit registers itself, with its patterns, when its package is linked in. checkrun
	// is the rest of a check.
	_ "github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
)

// corpusInputs reads distinct lines and some whole files from LOADWISE_JSRE_CORPUS, a list of source folders, when it
// is set.
func corpusInputs(t *testing.T) (lines []string, wholeFiles []string) {
	roots := filepath.SplitList(os.Getenv("LOADWISE_JSRE_CORPUS"))
	const maxFilesPerRoot, maxLinesPerRoot, wholeFileEvery = 150, 1500, 15
	seen := map[string]bool{}
	for _, root := range roots {
		files, rootLines := 0, 0
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return nil
			case files >= maxFilesPerRoot:
				return fs.SkipAll
			case entry.IsDir() && (entry.Name() == "node_modules" || entry.Name() == ".git"):
				return filepath.SkipDir
			case entry.IsDir():
				return nil
			}
			switch filepath.Ext(path) {
			case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".vue", ".svelte", ".json", ".prisma", ".sql", ".yml":
			default:
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil || len(data) > 200_000 {
				return nil
			}
			files++
			if files%wholeFileEvery == 1 {
				wholeFiles = append(wholeFiles, string(data))
			}
			for _, line := range strings.Split(string(data), "\n") {
				if line = strings.TrimSpace(line); line != "" && !seen[line] && rootLines < maxLinesPerRoot {
					seen[line] = true
					rootLines++
					lines = append(lines, line)
				}
			}
			return nil
		})
		if files == 0 {
			t.Fatalf("LOADWISE_JSRE_CORPUS folder %s has no source files", root)
		}
	}
	return lines, wholeFiles
}

// MustCompile leaves the compiling to the first match, so a pattern that is not valid must fail here.
func TestEveryPatternCompiles(t *testing.T) {
	for key, pattern := range jsre.CompiledPatterns() {
		if err := pattern.CompileError(); err != nil {
			t.Errorf("/%s: %v", key, err)
		}
	}
}

func TestAnInvalidPatternFailsEveryMatch(t *testing.T) {
	pattern := jsre.Invalid("(unclosed")
	for range 2 {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("a match of an invalid pattern answered")
				}
			}()
			pattern.Test("(unclosed")
		}()
	}
	if _, err := jsre.Compile("(unclosed", ""); err == nil {
		t.Error("Compile accepted an invalid pattern")
	}
}

// Every pattern the engine compiles: wherever the prefilter decides an answer, the regexp2 engine must give the same.
func TestPrefilterOverEnginePatterns(t *testing.T) {
	patterns := jsre.CompiledPatterns()
	if len(patterns) < 500 {
		t.Fatalf("only %d patterns are registered", len(patterns))
	}
	keys := make([]string, 0, len(patterns))
	for key := range patterns {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	lines, files := corpusInputs(t)
	random := rand.New(rand.NewPCG(7, 11))
	filtered, decisions := 0, 0
	for _, key := range keys {
		pattern := patterns[key]
		if _, _, ok := pattern.FilterVerdict(""); !ok {
			continue
		}
		filtered++
		inputs := append(fuzzedInputs(pattern.String(), random), lines...)
		inputs = append(inputs, files...)
		for _, input := range inputs {
			possible, decided, _ := pattern.FilterVerdict(input)
			if !decided {
				continue
			}
			decisions++
			if want := pattern.TestWithoutFilter(input); possible != want {
				t.Errorf("/%s: the prefilter answers %v on %q, regexp2 %v", key, possible, clip(input), want)
			}
		}
	}
	t.Logf("%d patterns, %d with a prefilter, %d inputs from the corpus, %d decisions checked", len(patterns), filtered,
		len(lines)+len(files), decisions)
}

// fuzzedInputs are random ASCII and non-ASCII strings built around fragments of the pattern source, so that many of
// them match or nearly match.
func fuzzedInputs(source string, random *rand.Rand) []string {
	pieces := []string{" ", "\n", "\r\n", "\t", "\v", "\f", "_", "-", ".", "/", "'", "\"", "@", ":", "=", "(", ")",
		"a", "Z", "0", "9", "é", "\u212a", "\u017f", "\u0130", "\u00a0", "😀", "\xff"}
	for _, field := range strings.FieldsFunc(source, func(r rune) bool { return strings.ContainsRune(`\[](){}|?*+^$`, r) }) {
		pieces = append(pieces, field, strings.ToUpper(field), strings.ToLower(field))
		if len(field) > 1 {
			pieces = append(pieces, field[:len(field)-1], field[1:])
		}
	}
	inputs := make([]string, 0, 160)
	for range 160 {
		var text strings.Builder
		for range 1 + random.IntN(8) {
			text.WriteString(pieces[random.IntN(len(pieces))])
		}
		inputs = append(inputs, text.String())
	}
	return inputs
}

func clip(text string) string {
	if len(text) > 120 {
		return text[:120] + "..."
	}
	return text
}
