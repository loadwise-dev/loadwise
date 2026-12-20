// Port of lib/shared/analysis/component-scripts.ts.
package sharedmisc

import (
	"bytes"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	componentFile = jsre.MustCompile(`\.(?:vue|svelte)$`, "i")
	// The suffix names no file a project imports, so module resolution never reaches a virtual script.
	virtualScript = jsre.MustCompile(`\.(?:vue|svelte)\.loadwise-script\.tsx?$`, "i")
)

// The packages whose projects write Vue or Svelte components.
var componentFrameworks = []string{"vue", "nuxt", "svelte", "@sveltejs/kit"}

var dependencyFields = []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"}

// A manifest is a small regular file; a larger one, or a link to a device, decides nothing.
const maxManifestBytes = 1 << 20

// byteOrderMark is the UTF-8 encoding of U+FEFF.
var byteOrderMark = []byte{0xEF, 0xBB, 0xBF}

const scriptSuffix = ".loadwise-script"

// TypeScript parses plain JavaScript too, and a `.ts` script needs no `allowJs` in the project's options.
var jsxLanguages = jskit.NewSet("jsx", "tsx")
var scriptLanguages = jskit.NewSet("", "js", "javascript", "ts", "typescript", "jsx", "tsx")
var scriptTypes = jskit.NewSet("", "module", "text/javascript", "application/javascript", "text/typescript")

// Appended after the component text, so no offset moves: each script is a module, as Vue and Svelte compile it,
// and its top-level names stay out of the global scope the other components' scripts see.
const moduleMarker = "\nexport {};\n"

// dynamicAttributeValue stands for the value of an attribute that is not a static string.
const dynamicAttributeValue = "\x00dynamic"

// Namespace stands for the TS module namespace import (`import * as componentScripts`) of O-perf-core and
// O-perf-parallel; their Go code calls the exported functions of this package directly.
const Namespace = "component-scripts"

// ExtractedScript is a component's virtual script.
type ExtractedScript struct {
	// Text is the component text with everything outside its script blocks blanked, then an empty export.
	Text      string
	Extension string // ".ts" or ".tsx"
}

// ComponentScripts holds the virtual scripts of one scan. `Select` swaps each component a config reports for its
// virtual script, once per scan; `Read` answers the compiler for a virtual path.
type ComponentScripts struct {
	fileSystem vfs.FS
	// currentDirectory is process.cwd(), which `path.resolve` of a relative component path starts from.
	currentDirectory string
	scripts          map[string]string
	analyzed         map[string]bool
	skippedFiles     *[]model.SkippedFile
	canonical        func(filename string) string
}

// ComponentSelection is the `{ roots, inputs }` result of ComponentScripts.Select.
type ComponentSelection struct {
	Roots  []string
	Inputs []string
}

// ComponentExtension is one entry of ComponentExtensions.
type ComponentExtension struct {
	Extension      string
	IsMixedContent bool
	ScriptKind     int
}

// ComponentExtensions are the extensions that make a config's `include` list Vue and Svelte components beside its
// sources. 7 is `ScriptKind.Deferred`. Read-only.
var ComponentExtensions = []ComponentExtension{
	{Extension: ".vue", IsMixedContent: true, ScriptKind: 7},
	{Extension: ".svelte", IsMixedContent: true, ScriptKind: 7},
}

// NewComponentScripts is `new ComponentScripts(skippedFiles, canonical)`. `fileSystem` is the leading file system
// parameter for the component reads of `Select`.
func NewComponentScripts(fileSystem vfs.FS, skippedFiles *[]model.SkippedFile, canonical func(filename string) string) *ComponentScripts {
	return &ComponentScripts{
		fileSystem:       fileSystem,
		currentDirectory: currentDirectoryOf(fileSystem),
		scripts:          map[string]string{},
		analyzed:         map[string]bool{},
		skippedFiles:     skippedFiles,
		canonical:        canonical,
	}
}

// Select is a config's roots with its reported components replaced by their virtual scripts, and the inputs to report:
// every virtual script, and each other source `analyzes` accepts. A component the scan does not report adds no types,
// since no import resolves to it.
func (scripts *ComponentScripts) Select(configRoots []string, analyzes func(filename string) bool, isSourceInput func(filename string) bool) ComponentSelection {
	roots := []string{}
	for _, filename := range configRoots {
		if !IsComponentFile(filename) {
			roots = append(roots, filename)
			continue
		}
		key := scripts.canonical(resolvePath(scripts.currentDirectory, filename))
		if scripts.analyzed[key] || !analyzes(filename) {
			continue
		}
		scripts.analyzed[key] = true
		if script, added := scripts.add(filename); added {
			roots = append(roots, script)
		}
	}
	reports := func(filename string) bool {
		_, isScript := ComponentOfScript(filename)
		return isScript || analyzes(filename)
	}
	inputs := []string{}
	for _, filename := range roots {
		if isSourceInput(filename) && reports(filename) {
			inputs = append(inputs, filename)
		}
	}
	return ComponentSelection{Roots: roots, Inputs: inputs}
}

func (scripts *ComponentScripts) add(component string) (string, bool) {
	absolute := resolvePath(scripts.currentDirectory, component)
	framework := "Vue"
	if strings.HasSuffix(jskit.ToLowerCase(absolute), ".svelte") {
		framework = "Svelte"
	}
	extracted, err := scripts.extract(absolute, framework)
	if err != nil {
		RecordSkippedComponent(scripts.currentDirectory, scripts.skippedFiles, absolute, err.Error())
		return "", false
	}
	if extracted == nil {
		return "", false
	}
	script := absolute + scriptSuffix + extracted.Extension
	scripts.scripts[scripts.canonical(script)] = extracted.Text
	return script, true
}

// extract is the `try` of ComponentScripts.add: the read and the extraction of one component.
func (scripts *ComponentScripts) extract(absolute string, framework string) (*ExtractedScript, error) {
	text, err := system.ReadComponentSource(scripts.fileSystem, absolute, framework)
	if err != nil {
		return nil, err
	}
	return ExtractComponentScript(absolute, text)
}

// Read is the text of a virtual script, with ok false for any other path.
func (scripts *ComponentScripts) Read(filename string) (string, bool) {
	if !virtualScript.Test(filename) {
		return "", false
	}
	text, ok := scripts.scripts[scripts.canonical(resolvePath(scripts.currentDirectory, filename))]
	return text, ok
}

// Reader is the compiler host's `readFile`, answering virtual paths before the disk.
func (scripts *ComponentScripts) Reader(readFile func(filename string) (string, bool)) func(filename string) (string, bool) {
	return func(filename string) (string, bool) {
		if text, ok := scripts.Read(filename); ok {
			return text, true
		}
		return readFile(filename)
	}
}

// Size is the number of virtual scripts.
func (scripts *ComponentScripts) Size() int {
	return len(scripts.scripts)
}

// IsComponentFile reports whether the file name ends in .vue or .svelte.
func IsComponentFile(filename string) bool {
	return componentFile.Test(filename)
}

// ComponentOfScript is the component a virtual script was extracted from; ok is false for any other file.
func ComponentOfScript(filename string) (string, bool) {
	if !virtualScript.Test(filename) {
		return "", false
	}
	// lastIndexOf is case-sensitive while the pattern is not: a miss is -1, which slice reads as "all but the last".
	index := strings.LastIndex(filename, scriptSuffix)
	if index < 0 {
		return jskit.Slice(filename, 0, -1), true
	}
	return filename[:index], true
}

// markupAttributeNamed is `attributes.find((candidate) => candidate.name === name)`.
func markupAttributeNamed(attributes []*template.MarkupAttribute, name string) *template.MarkupAttribute {
	for _, candidate := range attributes {
		if candidate.Name == name {
			return candidate
		}
	}
	return nil
}

// staticAttribute is the lower-cased static text of an attribute, dynamicAttributeValue for a dynamic one; ok is false
// when the attribute is absent.
func staticAttribute(attributes []*template.MarkupAttribute, name string) (string, bool) {
	attribute := markupAttributeNamed(attributes, name)
	if attribute == nil {
		return "", false
	}
	if attribute.Value.Kind == template.MarkupValueStatic {
		return jskit.ToLowerCase(jskit.Trim(attribute.Value.Text)), true
	}
	return dynamicAttributeValue, true
}

// scriptLanguage: an external `src` script or another language (`lang="coffee"`, a `text/x-template`) is not this
// component's code. ok is false for those.
func scriptLanguage(attributes []*template.MarkupAttribute) (string, bool) {
	if markupAttributeNamed(attributes, "src") != nil {
		return "", false
	}
	language, _ := staticAttribute(attributes, "lang")
	scriptType, _ := staticAttribute(attributes, "type")
	if scriptLanguages.Has(language) && scriptTypes.Has(scriptType) {
		return language, true
	}
	return "", false
}

type scriptBlock struct {
	start    int
	end      int
	language string
}

// templateScript is one script block the template parser reported: its attributes and the byte offsets of its body.
type templateScript struct {
	attributes []*template.MarkupAttribute
	start      int
	end        int
}

// parseTemplateScripts runs templateDocument(filename, text, dialect, { observers: { script } }) and returns the script
// blocks it reports. The error stands for the throw when the blocks cannot be located: the parser's budget and nesting
// limits. Any other panic is a defect and goes on.
func parseTemplateScripts(filename string, text string, dialect template.TemplateDialect) (scripts []templateScript, err error) {
	defer func() {
		switch recovered := recover().(type) {
		case nil:
		case *template.TemplateBraceBudgetError:
			scripts, err = nil, recovered
		case *template.TemplateNestingLimitError:
			scripts, err = nil, recovered
		default:
			panic(recovered)
		}
	}()
	template.TemplateDocument(filename, text, dialect, &template.TemplateDocumentOptions{
		Observers: &template.TemplateObservers{
			Script: func(_ string, attributes []*template.MarkupAttribute, start int, end int) {
				scripts = append(scripts, templateScript{attributes: attributes, start: start, end: end})
			},
		},
	})
	return scripts, nil
}

// scriptBlocks: the parser's offsets distinguish live scripts from identical bodies inside comments.
func scriptBlocks(filename string, text string) ([]scriptBlock, error) {
	dialect := template.DialectVue
	if strings.HasSuffix(jskit.ToLowerCase(filename), ".svelte") {
		dialect = template.DialectSvelte
	}
	reported, err := parseTemplateScripts(filename, text, dialect)
	if err != nil {
		return nil, err
	}
	blocks := []scriptBlock{}
	for _, script := range reported {
		if language, live := scriptLanguage(script.attributes); live {
			blocks = append(blocks, scriptBlock{start: script.start, end: script.end, language: language})
		}
	}
	return blocks, nil
}

// sliceBytes is text.slice(start, end) for byte offsets: empty when the range is empty.
func sliceBytes(text string, start int, end int) string {
	start, end = min(max(start, 0), len(text)), min(max(end, 0), len(text))
	if start >= end {
		return ""
	}
	return text[start:end]
}

// blankScriptText is `text.replaceAll(blankable, ' ')`: every UTF-16 code unit but a line break becomes a space, so a
// character outside the BMP (two code units) becomes two spaces and every UTF-16 offset stays.
func blankScriptText(text string) string {
	var blanked strings.Builder
	blanked.Grow(len(text))
	for _, character := range text {
		switch {
		case character == '\r' || character == '\n' || character == '\u2028' || character == '\u2029':
			blanked.WriteRune(character)
		case character > 0xFFFF:
			blanked.WriteString("  ")
		default:
			blanked.WriteByte(' ')
		}
	}
	return blanked.String()
}

// ExtractComponentScript is the scripts of one component, or nil when it has none to analyze. The error stands for the
// TS throw when the blocks cannot be located, so the caller can skip the component. Offsets are byte offsets of `text`.
func ExtractComponentScript(filename string, text string) (*ExtractedScript, error) {
	blocks, err := scriptBlocks(filename, text)
	if err != nil {
		return nil, err
	}
	hasScript := false
	for _, block := range blocks {
		if jskit.Trim(sliceBytes(text, block.start, block.end)) != "" {
			hasScript = true
			break
		}
	}
	if !hasScript {
		return nil, nil
	}
	var blanked strings.Builder
	cursor := 0
	for _, block := range blocks {
		blanked.WriteString(blankScriptText(sliceBytes(text, cursor, block.start)))
		blanked.WriteString(sliceBytes(text, block.start, block.end))
		cursor = block.end
	}
	blanked.WriteString(blankScriptText(sliceBytes(text, cursor, len(text))))
	blanked.WriteString(moduleMarker)
	extension := ".ts"
	for _, block := range blocks {
		if jsxLanguages.Has(block.language) {
			extension = ".tsx"
			break
		}
	}
	return &ExtractedScript{Text: blanked.String(), Extension: extension}, nil
}

// IsInComponentScript is true when `offset` of a component's text lies in one of its script blocks, where the source
// rules report.
func IsInComponentScript(filename string, text string, offset int) bool {
	if !IsComponentFile(filename) {
		return false
	}
	blocks, err := scriptBlocks(filename, text)
	if err != nil {
		// A component whose blocks cannot be located had no script analyzed.
		return false
	}
	for _, block := range blocks {
		if offset >= block.start && offset <= block.end {
			return true
		}
	}
	return false
}

// UsesComponentFramework reports whether a `package.json` in `directory` or a folder above it depends on Vue, Nuxt or
// Svelte. The native engine lists components with a second config parse, which projects without these frameworks skip.
// `seen` is the TS default parameter: nil starts an empty cache.
func UsesComponentFramework(fileSystem vfs.FS, directory string, seen map[string]bool) bool {
	if seen == nil {
		seen = map[string]bool{}
	}
	if known, ok := seen[directory]; ok {
		return known
	}
	declares := false
	manifestFile := joinPath(directory, "package.json")
	if fileSystem.FileExists(manifestFile) {
		// A folder without a readable manifest decides nothing; its parent may. `JSON.parse` rejects a byte order mark,
		// which the file system's own reader drops, so the manifest is read as it is on disk.
		if raw, ok := rule.ReadFileBytes(fileSystem, manifestFile); ok && len(raw) <= maxManifestBytes &&
			!bytes.HasPrefix(raw, byteOrderMark) {
			if manifest, isObject := manifestObject(string(raw)); isObject {
				declares = declaresComponentFramework(manifest)
			}
		}
	}
	parent := parentDirectory(directory)
	result := declares || (parent != directory && UsesComponentFramework(fileSystem, parent, seen))
	seen[directory] = result
	return result
}

func declaresComponentFramework(manifest map[string]jsonRaw) bool {
	for _, field := range dependencyFields {
		dependencies := jsonObjectEntries(manifest[field])
		for _, name := range componentFrameworks {
			if dependencies.Has(name) {
				return true
			}
		}
	}
	return false
}

// RecordSkippedComponent records a component whose scripts the scan skipped; `reason` may start with the component's
// own location. A nil `skippedFiles` records nothing. `currentDirectory` is process.cwd() of the scan.
func RecordSkippedComponent(currentDirectory string, skippedFiles *[]model.SkippedFile, component string, reason string) {
	file := system.RelativeToCurrentDirectory(currentDirectory, component)
	located := reason
	if !strings.HasPrefix(reason, file) {
		located = file + ": " + reason
	}
	if skippedFiles != nil {
		recordSkippedFile(skippedFiles, model.SkippedFile{File: file, Reason: located},
			system.TerminalSafe(located+" Skipped the script blocks of that component."))
	}
}

// recordSkippedFile is recordSkippedFile of lib/shared/reporting/coverage-notes.ts, which stays in Node: a skipped file
// is listed once.
// TODO(F-scan-program): Node prints `'Note: ' + note` to stderr when the pair is new; the Go side only records it.
func recordSkippedFile(skippedFiles *[]model.SkippedFile, skipped model.SkippedFile, note string) {
	for _, recorded := range *skippedFiles {
		if recorded == skipped {
			return
		}
	}
	*skippedFiles = append(*skippedFiles, skipped)
}

// ToComponentFinding moves a finding from a virtual script to its component. The offsets match, but an automatic fix
// is built for a whole TypeScript file and could edit outside the script block, so component findings carry none.
func ToComponentFinding(finding *rule.Finding, scriptFile string) *rule.Finding {
	file := scriptFile
	if known, ok := finding.Get("file"); ok {
		if text, isText := known.(string); isText {
			file = text
		}
	}
	if component, isScript := ComponentOfScript(file); isScript {
		finding.Set("file", component)
		finding.Delete("fix")
	}
	// A finding on an ordinary module can still refer to a script block in another file.
	for _, key := range []string{"trace", "related"} {
		locations, ok := finding.Get(key)
		if !ok {
			continue
		}
		switch list := locations.(type) {
		case []*rule.Object:
			for _, location := range list {
				moveLocationToComponent(location)
			}
		case []any:
			for _, location := range list {
				if object, isObject := location.(*rule.Object); isObject {
					moveLocationToComponent(object)
				}
			}
		}
	}
	return finding
}

func moveLocationToComponent(location *rule.Object) {
	if location == nil {
		return
	}
	known, ok := location.Get("file")
	if !ok {
		return
	}
	if text, isText := known.(string); isText {
		if original, isScript := ComponentOfScript(text); isScript {
			location.Set("file", original)
		}
	}
}
