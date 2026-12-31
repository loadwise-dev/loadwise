package corerules

import (
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The uses of a component in its package, for the proof that a label is around each of them.

var (
	labelOpening = regexp.MustCompile(`<label[\s>]`)
	labelTarget  = regexp.MustCompile(`\s(?:for|htmlFor|:for|v-bind:for)\s*=`)
	registration = regexp.MustCompile(`\bcomponents\s*:\s*\{[^{}]*\}`)
	// An import path that a package manager does not resolve: relative, or under one of the usual aliases.
	projectImport = regexp.MustCompile(`^(?:[./~#$]|@/|src/)`)
)

// callerPatterns are the forms in which a source may name the component without rendering it, and its tags.
type callerPatterns struct {
	// harmless mentions render nothing; renamed ones let another name render the component.
	harmless, renamed, tags, mention, imported, defined *regexp.Compiled
}

func newCallerPatterns(name, extension string) callerPatterns {
	either := name
	if extension == ".vue" {
		either = `(?:` + name + `|` + kebabName(name) + `)`
	}
	fromOwnModule := `\s*from\s*['"][^'"\n]*/` + name + `(?:` + regexp.QuoteMeta(extension) + `)?['"]`
	harmless := `</` + either + `\s*>|\bimport\s+` + name + fromOwnModule +
		`|\bimport\s*(?:type\s*)?\{[^{}]*\b` + name + `\b[^{}]*\}\s*from\s*['"][^'"\n]*['"]` +
		`|\bexport\s+(?:async\s+)?(?:function|const|let)\s+` + name + `\b` +
		`|\b(?:function|const|let)\s+` + name + `\b`
	return callerPatterns{
		harmless: template.DynamicPattern(harmless),
		renamed:  template.DynamicPattern(`\b` + name + `\s+as\b`),
		tags:     template.DynamicPattern(`<` + either + `[\s/>]`),
		mention:  template.DynamicPattern(either + `\b`),
		imported: template.DynamicPattern(`\bimport\b[^;'"]*\b` + name + `\b[^;'"]*from\s*['"]([^'"\n]+)['"]`),
		defined:  template.DynamicPattern(`\b(?:function|const|let|var|class)\s+` + name + `\b`),
	}
}

func kebabName(name string) string {
	return strings.ToLower(componentWordStart.ReplaceAllString(name, "${1}-${2}"))
}

// withoutRegistration drops a Vue `components` option that registers the component under its own name, which only makes
// its tags work.
func (patterns callerPatterns) withoutRegistration(source string) string {
	return registration.ReplaceAllStringFunc(source, func(option string) string {
		for _, entry := range strings.Split(strings.TrimRight(option[strings.IndexByte(option, '{')+1:], "}"), ",") {
			key, value, renamed := strings.Cut(entry, ":")
			key = strings.Trim(strings.TrimSpace(key), `'"`)
			if renamed && patterns.mention.MatchString(value) && patterns.mention.FindString(key) != key {
				return option
			}
		}
		return " "
	})
}

// labelledUses counts the labelled tags of the component in one source. proven is false when a tag has no label around
// it, or when the name remains in a form that may render it elsewhere.
func labelledUses(source string, patterns callerPatterns) (uses int, proven bool) {
	source = withoutComments(markupComment.ReplaceAllString(source, " "))
	if patterns.renamed.MatchString(source) {
		return 0, false
	}
	for _, imported := range patterns.imported.FindAllStringSubmatch(source, -1) {
		// A library may have a component of the same name.
		if !projectImport.MatchString(imported[1]) {
			return 0, false
		}
	}
	source = patterns.harmless.ReplaceAllString(patterns.withoutRegistration(source), " ")
	tags := patterns.tags.FindAllStringIndex(source, -1)
	var rest strings.Builder
	written := 0
	for _, tag := range tags {
		if !insideTextLabel(source, tag[0]) {
			return 0, false
		}
		rest.WriteString(source[written:tag[0]])
		written = tag[1]
	}
	rest.WriteString(source[written:])
	return len(tags), !patterns.mention.MatchString(rest.String())
}

// insideTextLabel is true when the position is inside a `<label>` that names its first control, this one, with text.
func insideTextLabel(source string, position int) bool {
	openings := labelOpening.FindAllStringIndex(source[:position], -1)
	if openings == nil {
		return false
	}
	start := openings[len(openings)-1][0]
	contentStart := start + tagLength(source[start:])
	closing := strings.Index(source[position:], "</label>")
	if closing < 0 || contentStart > position || strings.Contains(source[start:position], "</label>") {
		return false
	}
	opening, before := source[start:contentStart], source[contentStart:position]
	// A label names one control, so the later ones of a repetition have no name.
	repeated := insideRepetition(before) || strings.Contains(before+source[position:position+tagLength(source[position:])], "v-for")
	return !repeated && !strings.HasSuffix(opening, "/>") && !labelTarget.MatchString(opening) &&
		firstLabelTaker(before) < 0 && showsText(source[contentStart:position+closing])
}

// tagLength is the length of the tag that starts the source, reading over quoted and braced attribute values.
func tagLength(source string) int {
	depth := 0
	var quote byte
	for index := 0; index < len(source); index++ {
		switch character := source[index]; {
		case quote != 0:
			if character == quote {
				quote = 0
			}
		case character == '"' || character == '\'' || character == '`':
			quote = character
		case character == '{':
			depth++
		case character == '}':
			depth--
		case character == '>' && depth == 0:
			return index + 1
		}
	}
	return len(source)
}

var tagStart = regexp.MustCompile(`^</?[A-Za-z]`)
var writtenWord = regexp.MustCompile(`\p{L}`)

// showsText is true when the markup holds written text or an expression for text outside its tags.
func showsText(markup string) bool {
	for index := 0; index < len(markup); {
		switch rest := markup[index:]; {
		case tagStart.MatchString(rest):
			index += tagLength(rest)
		case rest[0] == '{':
			length := bracedLength(rest)
			if isTextExpression(rest[:length]) {
				return true
			}
			index += length
		case writtenWord.MatchString(string([]rune(rest[:min(len(rest), 4)])[0])):
			return true
		default:
			index++
		}
	}
	return false
}

func bracedLength(source string) int {
	depth := 0
	for index := 0; index < len(source); index++ {
		switch source[index] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return index + 1
			}
		}
	}
	return len(source)
}

var namesIcon = regexp.MustCompile(`(?i)icon$`)

// A template block such as `{#if}` is no text, an expression that renders elements may render none with text, and one
// behind a condition shows its text in one state only.
func isTextExpression(expression string) bool {
	inner := strings.TrimSpace(strings.Trim(expression, "{}"))
	return inner != "" && !strings.ContainsAny(inner[:1], "#/:@") && !strings.Contains(inner, "<") && !strings.Contains(inner, "&&") &&
		!namesIcon.MatchString(inner) && writtenWord.MatchString(inner)
}

func everyProjectUseIsLabelled(context *RuleContext, name string) bool {
	// A JSX document is named relative to the scanned folder and keeps its location apart.
	file := context.Document.SourcePath
	if file == "" {
		file = context.Document.File
	}
	if context.FileSystem == nil || !isAbsolutePath(file) {
		return false
	}
	file = tspath.NormalizePath(file)
	directory := nearestPackage(context.FileSystem, file)
	if directory == "" || mayServeOtherPackages(context.FileSystem, directory) {
		return false
	}
	extension := path.Ext(file)
	patterns := newCallerPatterns(name, extension)
	total := 0
	for _, source := range sourcesNaming(packageCode(context.FileSystem, directory), name) {
		if source.path != file && isNamesake(source, file, patterns) {
			return false
		}
		if source.path == file && (extension == ".vue" || extension == ".svelte") {
			continue
		}
		uses, proven := labelledUses(source.text, patterns)
		if !proven {
			return false
		}
		total += uses
	}
	return total > 0
}

// sourcesNaming are the sources that mention the component or stand in a file of its name.
func sourcesNaming(sources []packageSource, name string) []packageSource {
	kebab := kebabName(name)
	return slices.DeleteFunc(slices.Clone(sources), func(source packageSource) bool {
		return !strings.Contains(source.text, name) && !strings.Contains(source.text, kebab) && !strings.Contains(source.path, name)
	})
}

// isNamesake is true for another component of the same name, whose uses cannot be told apart by the name.
func isNamesake(source packageSource, file string, patterns callerPatterns) bool {
	extension := path.Ext(file)
	if extension == ".vue" || extension == ".svelte" {
		return tspath.GetBaseFileName(source.path) == tspath.GetBaseFileName(file)
	}
	return patterns.defined.MatchString(source.text)
}

// Fields by which a manifest offers the package's code to other projects.
var libraryFields = []string{"exports", "svelte", "module", "types", "typings", "peerDependencies"}

// mayServeOtherPackages is true for a library, and for a package with an entry inside another package, such as one of a
// workspace: others may use its components without a label. An application names its entry in `main` too.
func mayServeOtherPackages(fileSystem vfs.FS, directory string) bool {
	text, readable := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	var manifest map[string]json.RawMessage
	if !readable || json.Unmarshal([]byte(text), &manifest) != nil {
		return true
	}
	if slices.ContainsFunc(libraryFields, func(field string) bool { return manifest[field] != nil }) {
		return true
	}
	return manifest["main"] != nil && nearestPackage(fileSystem, directory) != ""
}

type packageSource struct{ path, text string }

// How much code of one package is held for the scan.
const maxPackageCode = 64 << 20

var packageFilesKey = rule.NewKey[*sync.Map]("a11y.package-component-sources")

// packageFiles is the code of one package.
type packageFiles struct {
	// hasPages: the package holds pages of a documentation or content site, which use components in a syntax of their own.
	hasPages bool
	// sources reads the files, once. It is nil when the package cannot be read whole.
	sources func() []packageSource
	// cloning are the sources that copy elements, perhaps with props added.
	cloning func() []packageSource
}

const clonesElement = "cloneElement"

// packageCode is the code of one package, read once per scan. It is nil when the package cannot be read whole, or
// when it holds pages in a syntax that is not read here.
func packageCode(fileSystem vfs.FS, directory string) []packageSource {
	files := filesOfPackage(fileSystem, directory)
	if files.hasPages {
		return nil
	}
	return files.sources()
}

func filesOfPackage(fileSystem vfs.FS, directory string) *packageFiles {
	list := func() *packageFiles { return listPackage(fileSystem, directory) }
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		return list()
	}
	shared := packageFilesKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	once, _ := shared.LoadOrStore(directory, sync.OnceValue(list))
	return once.(func() *packageFiles)()
}

var errUnreadPackage = errors.New("package cannot be read whole")

func listPackage(fileSystem vfs.FS, directory string) *packageFiles {
	files := &packageFiles{}
	var paths []string
	err := fileSystem.WalkDir(directory, func(file string, entry vfs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && (entry.Name() == "node_modules" || entry.Name() == ".git"):
			return fs.SkipDir
		case entry.IsDir():
			return nil
		case isComponentPage(entry.Name()):
			files.hasPages = true
		case !isLanguageSource(entry.Name()):
			return nil
		}
		if len(paths) == maxReferenceSources {
			return errUnreadPackage
		}
		paths = append(paths, file)
		return nil
	})
	files.sources = sync.OnceValue(func() []packageSource {
		if err != nil {
			return nil
		}
		return readPackageCode(fileSystem, paths)
	})
	files.cloning = sync.OnceValue(func() []packageSource {
		return slices.DeleteFunc(slices.Clone(files.sources()), func(source packageSource) bool { return !strings.Contains(source.text, clonesElement) })
	})
	return files
}

// Pages of a documentation or content site, which import and render components as a script does.
func isComponentPage(name string) bool {
	return strings.HasSuffix(name, ".mdx") || strings.HasSuffix(name, ".astro")
}

// How many files of a package are read at the same time.
const packageReaders = 8

// readPackageCode leaves out files that are too large to be written by hand. It is nil when any other cannot be read.
func readPackageCode(fileSystem vfs.FS, paths []string) []packageSource {
	read := make([]packageSource, len(paths))
	var next, size atomic.Int64
	var failed atomic.Bool
	var readers parallel.Group
	for range min(packageReaders, len(paths)) {
		readers.Go(func() {
			for index := next.Add(1) - 1; index < int64(len(paths)) && !failed.Load(); index = next.Add(1) - 1 {
				text, err := system.ReadBoundedSource(fileSystem, paths[index], "Component source")
				var oversized *system.RangeError
				if errors.As(err, &oversized) {
					continue
				}
				if err != nil || size.Add(int64(len(text))) > maxPackageCode {
					failed.Store(true)
					return
				}
				read[index] = packageSource{tspath.NormalizePath(paths[index]), text}
			}
		})
	}
	readers.Wait()
	if failed.Load() {
		return nil
	}
	return slices.DeleteFunc(read, func(source packageSource) bool { return source.path == "" })
}
