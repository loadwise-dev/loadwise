// Port of lib/maintainability/unused/unused-dependencies.ts.
package rootunused

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const manifestFile = "package.json"

// packageName, packageToken and the other Go regexps below use only ASCII classes, literal characters and anchors (no
// \s \d \w \b, lookaround or backreference), so RE2 matches as JavaScript does.
var packageName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

var explicitDependencies = []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies"}

var dependencyDeclarations = jskit.NewSet("dependencies", "devDependencies", "optionalDependencies", "peerDependencies", "overrides", "resolutions")

var packageToken = regexp.MustCompile(`[@a-zA-Z0-9._-]+(?:/[@a-zA-Z0-9._-]+)*`)

// nodeModulesSegment is the separator of /(?:^|\/)node_modules\//.
var nodeModulesSegment = regexp.MustCompile(`(?:^|/)node_modules/`)

// lockfiles and binaryAssets carry the i flag in the TS; they run on ASCII-lowercased file names (see asciiLower),
// which is what a case-insensitive match without the u flag compares.
var lockfiles = regexp.MustCompile(`(?:^|/)(?:package-lock\.json|npm-shrinkwrap\.json|pnpm-lock\.ya?ml|yarn\.lock|bun\.lockb?)$`)

var binaryAssets = regexp.MustCompile(`\.(?:png|jpe?g|gif|ico|webp|avif|woff2?|ttf|otf|pdf|zip|gz|tgz|7z|rar|mp3|mp4|m4a|wav|ogg|webm|mov|wasm|sqlite3?|db|xlsx|docx|pptx|jar|exe|dll|so|dylib)$`)

// workspaceTools is the /iu pattern of the workspace check; Go's (?i) folds as the u flag does.
var workspaceTools = regexp.MustCompile(`(?i)(?:^|/)(?:pnpm-workspace\.yaml|lerna\.json)$`)

const (
	nulByte              = 0
	utf16LittleEndianBom = 0xfffe
	utf16BigEndianBom    = 0xfeff
)

// These packages can be injected into emitted output without a source-level import.
var compilerRuntimes = jskit.NewSet(
	"tslib",
	"@babel/runtime",
	"@babel/runtime-corejs2",
	"@babel/runtime-corejs3",
	"core-js",
	"core-js-pure",
	"regenerator-runtime",
	"@swc/helpers",
)

// untrackedLoader contains a backtick, which a Go raw string cannot hold.
var untrackedLoader = jsre.MustCompile(
	`\bcreateRequire\b|\b(?:import|require(?:\s*\.\s*resolve)?)\s*\(\s*(?:`+"`"+`(?!\.)[^`+"`"+`\\\r\n]*\$\{|(['"])(?!\.)[^'"\r\n]*\1\s*\+)`, "u")

const manualReview = "Check deployment, plug-in and integration usage before removing the dependency."

var installedSections = []string{"dependencies", "optionalDependencies", "peerDependencies", "peerDependenciesMeta"}

var variablePreload = jsre.MustCompile(`(?:--(?:require|import|loader)|(?:^|\s)-r)(?:[=\s]+)["']?(?:\$|%)`, "")

var moduleRequire = jsre.MustCompile(`\bmodule\s*\.\s*require\b`, "")

var scriptLoadCall = jsre.MustCompile(`\b(?:require|import)\s*\(`, "")

// PackageInventory is the interface PackageInventory.
type PackageInventory struct {
	Inventory    []string
	Usages       []model.ModuleUsage
	Declarations []model.DeclarationUsage
}

// asciiLower lowercases A-Z only: what the JavaScript i flag compares without the u flag.
func asciiLower(text string) string {
	lowered := []byte(text)
	for index, character := range lowered {
		if character >= 'A' && character <= 'Z' {
			lowered[index] = character + ('a' - 'A')
		}
	}
	return string(lowered)
}

// readBoundedFixText is readBoundedFixText of lib/shared/fix/read-fix-text.ts: the UTF-8 text of a regular file of at
// most maximumBytes, or ok false (the TS throws on an unreadable file and returns undefined on the rest; every caller
// treats both alike). It reads the stored bytes through the engine's file system, so every read is reported to the
// outcome cache, and keeps a UTF-8 byte order mark as Node's toString does.
// TODO(F-scan-program): Node keeps readBoundedFixText; the Go side only needs the same answer for the same bytes.
func readBoundedFixText(fileSystem vfs.FS, filename string, maximumBytes int) (string, bool) {
	info := fileSystem.Stat(filename)
	if info == nil || !info.Mode().IsRegular() || info.Size() > int64(maximumBytes) {
		return "", false
	}
	content, readable := rule.ReadFileBytes(fileSystem, filename)
	// A file that grew past the observed size is not complete evidence.
	if !readable || int64(len(content)) > info.Size() || !utf8.Valid(content) {
		return "", false
	}
	return string(content), true
}

func readEvidence(fileSystem vfs.FS, filename string) (string, bool) {
	return readBoundedFixText(fileSystem, filename, maintanalysis.MaxConsumerBytes)
}

// isBinaryData: a UTF-16 script can contain NUL bytes and still name packages. Keep its usage evidence incomplete.
func isBinaryData(fileSystem vfs.FS, filename string) bool {
	info := fileSystem.Stat(filename)
	if info == nil || info.Size() > int64(maintanalysis.MaxConsumerBytes) {
		return false
	}
	content, readable := rule.ReadFileBytes(fileSystem, filename)
	if !readable {
		return false
	}
	if len(content) >= 2 {
		byteOrderMark := uint16(content[0])<<8 | uint16(content[1])
		if byteOrderMark == utf16LittleEndianBom || byteOrderMark == utf16BigEndianBom {
			return false
		}
	}
	return bytes.IndexByte(content, nulByte) >= 0
}

// decodeJSONValue reads one JSON value with objects as rule.Object, so keys keep the order JSON.parse gives them.
func decodeJSONValue(decoder *json.Decoder) (any, bool) {
	token, err := decoder.Token()
	if err != nil {
		return nil, false
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return token, true
	}
	if delimiter == '{' {
		object := rule.NewObject()
		for decoder.More() {
			keyToken, keyErr := decoder.Token()
			key, isKey := keyToken.(string)
			if keyErr != nil || !isKey {
				return nil, false
			}
			value, valid := decodeJSONValue(decoder)
			if !valid {
				return nil, false
			}
			object.Set(key, value)
		}
		if _, closeErr := decoder.Token(); closeErr != nil {
			return nil, false
		}
		return object, true
	}
	items := []any{}
	for decoder.More() {
		value, valid := decodeJSONValue(decoder)
		if !valid {
			return nil, false
		}
		items = append(items, value)
	}
	if _, closeErr := decoder.Token(); closeErr != nil {
		return nil, false
	}
	return items, true
}

// recordOf is isRecord(value) for what decodeJSONValue produces: not null, not an array.
func recordOf(value any) (*rule.Object, bool) {
	record, isRecord := value.(*rule.Object)
	return record, isRecord
}

// manifestObject returns nil where the TS returns undefined.
func manifestObject(text string, present bool) *rule.Object {
	if !present {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(strings.TrimPrefix(text, "\uFEFF")))
	value, valid := decodeJSONValue(decoder)
	if !valid {
		return nil
	}
	if _, trailing := decoder.Token(); trailing != io.EOF {
		return nil
	}
	record, isRecord := recordOf(value)
	if !isRecord {
		return nil
	}
	return record
}

func declaredNames(manifest *rule.Object, section string) []string {
	value, _ := manifest.Get(section)
	names, isRecord := recordOf(value)
	if !isRecord {
		return []string{}
	}
	declared := []string{}
	for _, name := range names.Keys() {
		if packageName.MatchString(name) {
			declared = append(declared, name)
		}
	}
	return declared
}

// installedFile returns ok false where the TS returns undefined.
func installedFile(fileSystem vfs.FS, root string, directory string, name string) (string, bool) {
	manifest := path.Join(directory, name, manifestFile)
	if !fileSystem.FileExists(manifest) {
		return "", false
	}
	filename := fileSystem.Realpath(manifest)
	if system.IsPathInside(root, filename) {
		return filename, true
	}
	return "", false
}

// pendingFiles is the Set the TS iterates while it grows: a file added during the loop is visited by it.
type pendingFiles struct {
	order []string
	seen  map[string]bool
}

func newPendingFiles() *pendingFiles {
	return &pendingFiles{seen: map[string]bool{}}
}

func (pending *pendingFiles) add(filename string) {
	if pending.seen[filename] {
		return
	}
	pending.seen[filename] = true
	pending.order = append(pending.order, filename)
}

// isTruthy is JavaScript truthiness of a parsed JSON value.
func isTruthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	}
	return true
}

func candidatesFor(fileSystem vfs.FS, root string, manifest *rule.Object, pending *pendingFiles) map[string]bool {
	dependencies := jskit.NewSet[string]()
	for _, section := range explicitDependencies {
		for _, name := range declaredNames(manifest, section) {
			dependencies.Add(name)
		}
	}
	installed := map[string]*rule.Object{}
	for _, name := range dependencies.Values() {
		filename, found := installedFile(fileSystem, root, path.Join(root, "node_modules"), name)
		if !found {
			continue
		}
		text, readable := readEvidence(fileSystem, filename)
		metadata := manifestObject(text, readable)
		if metadata == nil {
			return map[string]bool{}
		}
		installed[name] = metadata
		pending.add(filename)
	}
	implied := jskit.NewSet[string]()
	for _, name := range declaredNames(manifest, "optionalDependencies") {
		implied.Add(name)
	}
	for _, name := range declaredNames(manifest, "peerDependencies") {
		implied.Add(name)
	}
	dependencyValue, _ := manifest.Get("dependencies")
	runtime, isRecord := recordOf(dependencyValue)
	if !isRecord {
		runtime = rule.NewObject()
	}
	candidates := map[string]bool{}
	for _, name := range declaredNames(manifest, "dependencies") {
		metadata := installed[name]
		if metadata == nil {
			continue
		}
		targetValue, _ := metadata.Get("name")
		target, isString := targetValue.(string)
		if !isString {
			continue
		}
		rangeValue, _ := runtime.Get(name)
		versionRange, rangeIsString := rangeValue.(string)
		alias := rangeIsString && (versionRange == "npm:"+target || strings.HasPrefix(versionRange, "npm:"+target+"@"))
		// A package providing a CLI can be invoked under a separate executable name or by a deployment script.
		binValue, _ := metadata.Get("bin")
		if (target == name || alias) &&
			!isTruthy(binValue) &&
			!compilerRuntimes.Has(target) &&
			!implied.Has(name) &&
			!strings.HasPrefix(target, "@types/") {
			candidates[name] = true
		}
	}
	return candidates
}

// moduleLookupDirectories is createRequire(filename).resolve.paths('package') restricted to the directories below
// root: Node's node_modules folders of the file's directory and each ancestor, skipping an ancestor that is itself a
// node_modules folder. The global folders it appends lie outside the project and are filtered out by the caller.
func moduleLookupDirectories(filename string) []string {
	directories := []string{}
	for directory := path.Dir(filename); ; {
		if path.Base(directory) != "node_modules" {
			directories = append(directories, strings.TrimSuffix(directory, "/")+"/node_modules")
		}
		parent := path.Dir(directory)
		if parent == directory || parent == "." {
			break
		}
		directory = parent
	}
	return directories
}

func omitInstalledRequirements(fileSystem vfs.FS, root string, pending *pendingFiles, candidates map[string]bool) {
	for position := 0; position < len(pending.order); position++ {
		filename := pending.order[position]
		if len(candidates) == 0 {
			return
		}
		text, readable := readEvidence(fileSystem, filename)
		metadata := manifestObject(text, readable)
		if metadata == nil {
			clear(candidates)
			return
		}
		directories := []string{}
		for _, directory := range moduleLookupDirectories(filename) {
			if system.IsPathInside(root, directory) {
				directories = append(directories, directory)
			}
		}
		names := jskit.NewSet[string]()
		for _, section := range installedSections {
			for _, name := range declaredNames(metadata, section) {
				names.Add(name)
			}
		}
		for _, name := range names.Values() {
			delete(candidates, name)
			if target, found := firstInstalledFile(fileSystem, root, directories, name); found {
				pending.add(target)
			}
		}
	}
}

func firstInstalledFile(fileSystem vfs.FS, root string, directories []string, name string) (string, bool) {
	for _, directory := range directories {
		if target, found := installedFile(fileSystem, root, directory, name); found {
			return target, true
		}
	}
	return "", false
}

func omitTextReferences(candidates map[string]bool, text string) {
	for _, token := range packageToken.FindAllString(text, -1) {
		delete(candidates, system.PackageNameOf(token))
		if strings.Contains(token, "node_modules/") {
			for _, installed := range nodeModulesSegment.Split(token, -1)[1:] {
				delete(candidates, system.PackageNameOf(installed))
			}
		}
	}
}

func hasCompleteEvidence(fileSystem vfs.FS, root string, candidates map[string]bool, inputs PackageInventory) bool {
	for _, usage := range inputs.Usages {
		for _, site := range usage.DynamicUnresolved {
			if site.Directory == nil && !site.Absolute {
				return false
			}
		}
	}
	// Type-only, static, and literal runtime imports count, including escaped string literals the text
	// pass would otherwise miss.
	omitUnresolved := func(source model.DeclarationUsage) {
		for _, unresolved := range source.Unresolved {
			delete(candidates, system.PackageNameOf(unresolved.Specifier))
		}
		for _, uncertain := range source.UncertainTypeImports {
			delete(candidates, system.PackageNameOf(uncertain.Specifier))
		}
	}
	for _, usage := range inputs.Usages {
		omitUnresolved(usage.DeclarationUsage)
	}
	for _, declaration := range inputs.Declarations {
		omitUnresolved(declaration)
	}
	for _, file := range inputs.Inventory {
		if len(candidates) == 0 {
			return false
		}
		if file == manifestFile || lockfiles.MatchString(asciiLower(file)) || binaryAssets.MatchString(asciiLower(file)) {
			continue
		}
		filename := path.Join(system.NormalizeSlashes(root), file)
		text, readable := readEvidence(fileSystem, filename)
		if !readable && isBinaryData(fileSystem, filename) {
			continue
		}
		if !readable ||
			untrackedLoader.Test(text) ||
			variablePreload.Test(text) ||
			moduleRequire.Test(text) {
			return false
		}
		if strings.HasSuffix(file, "/package.json") {
			nested := manifestObject(text, true)
			if nested == nil {
				return false
			}
			if _, defined := nested.Get("workspaces"); defined {
				return false
			}
		}
		omitTextReferences(candidates, text)
	}
	return true
}

func manifestFindings(text string, names map[string]bool) []*rule.Finding {
	// The compiler wants an absolute file name; nothing reads it back (the finding's file is manifestFile).
	rootedManifest := "/" + manifestFile
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: rootedManifest, Path: tspath.Path(rootedManifest)}, text, core.ScriptKindJSON)
	statements := source.Statements.Nodes
	if len(statements) == 0 || !ast.IsExpressionStatement(statements[0]) || !ast.IsObjectLiteralExpression(statements[0].Expression()) {
		return []*rule.Finding{}
	}
	var dependencies *ast.Node
	for _, property := range statements[0].Expression().Properties() {
		if ast.IsPropertyAssignment(property) && ast.IsStringLiteral(property.Name()) && property.Name().Text() == "dependencies" {
			dependencies = property
			break
		}
	}
	if dependencies == nil || !ast.IsPropertyAssignment(dependencies) || !ast.IsObjectLiteralExpression(dependencies.Initializer()) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	for _, property := range dependencies.Initializer().Properties() {
		if !ast.IsPropertyAssignment(property) || !ast.IsStringLiteral(property.Name()) || !names[property.Name().Text()] {
			continue
		}
		line, character := tsx.ECMALineAndCharacter(source, tsx.Start(source, property.Name()))
		finding := rule.EmptyFinding()
		finding.Set("ruleId", "unused-dependency").
			Set("file", manifestFile).
			Set("line", line+1).
			Set("column", character+1).
			Set("message", "No references to the installed runtime dependency \""+property.Name().Text()+"\" were found in this project.").
			Set("suggestion", manualReview)
		findings = append(findings, finding)
	}
	return findings
}

// usageText is JSON.stringify(Object.entries(manifest).filter(([name]) => !dependencyDeclarations.has(name))).
func usageText(manifest *rule.Object) string {
	entries := []any{}
	for _, name := range manifest.Keys() {
		if dependencyDeclarations.Has(name) {
			continue
		}
		value, _ := manifest.Get(name)
		entries = append(entries, []any{name, value})
	}
	return jskit.JSONStringify(entries)
}

// CheckUnusedDependencies is checkUnusedDependencies. It reads package.json, installed manifests and consumer files.
func CheckUnusedDependencies(fileSystem vfs.FS, root string, inputs PackageInventory) []*rule.Finding {
	inventory := inputs.Inventory
	if !containsString(inventory, manifestFile) {
		return []*rule.Finding{}
	}
	for _, file := range inventory {
		if workspaceTools.MatchString(file) {
			return []*rule.Finding{}
		}
	}
	manifestText, manifestRead := readEvidence(fileSystem, path.Join(system.NormalizeSlashes(root), manifestFile))
	manifest := manifestObject(manifestText, manifestRead)
	if !manifestRead || manifest == nil {
		return []*rule.Finding{}
	}
	if private, _ := manifest.Get("private"); private != true {
		return []*rule.Finding{}
	}
	if _, hasWorkspaces := manifest.Get("workspaces"); hasWorkspaces {
		return []*rule.Finding{}
	}

	scriptsValue, _ := manifest.Get("scripts")
	if scripts, isRecord := recordOf(scriptsValue); isRecord {
		for _, name := range scripts.Keys() {
			value, _ := scripts.Get(name)
			if script, isString := value.(string); isString && (variablePreload.Test(script) || scriptLoadCall.Test(script)) {
				return []*rule.Finding{}
			}
		}
	}
	directory := fileSystem.Realpath(root)
	pending := newPendingFiles()
	candidates := candidatesFor(fileSystem, directory, manifest, pending)
	for _, file := range inventory {
		if hasJsxExtension(file) {
			// JSX can load the configured JSX runtime even without a literal React or Preact import.
			for _, name := range []string{"react", "react-dom", "preact"} {
				delete(candidates, name)
			}
			break
		}
	}
	omitTextReferences(candidates, usageText(manifest))
	if len(candidates) == 0 || !hasCompleteEvidence(fileSystem, root, candidates, inputs) {
		return []*rule.Finding{}
	}
	omitInstalledRequirements(fileSystem, directory, pending, candidates)
	return manifestFindings(manifestText, candidates)
}

// hasJsxExtension is /\.[jt]sx$/i.test(file).
func hasJsxExtension(file string) bool {
	if len(file) < 4 {
		return false
	}
	tail := asciiLower(file[len(file)-4:])
	return tail == ".jsx" || tail == ".tsx"
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
