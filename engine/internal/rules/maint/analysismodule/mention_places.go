package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

type importKind int

const (
	notImported importKind = iota
	moduleImport
	// mockedImport replaces a module in a test. That alone does not make the module used.
	mockedImport
)

// pathReference is a path as a text writes it, and where.
type pathReference struct {
	path       string
	start, end int
	importing  importKind
	// ownScheme is an address such as resource://shop/, under which an application serves its own files.
	ownScheme bool
	// joined is whether the path was put together from the arguments of a call.
	joined bool
}

// lookBehind bounds how far before a path its statement or list is read.
const lookBehind = 600

func (document *mentionDocument) before(position int) string {
	return document.text[max(0, position-lookBehind):position]
}

var importBefore = regexp.MustCompile("\\b(?:import|require)\\s*\\(\\s*[\"'`]$")
var fromBefore = regexp.MustCompile(`\bfrom\s*["']$`)

// actualBefore loads the real module, although a mock may be what it is for.
var actualBefore = regexp.MustCompile("\\b(?:require|import)Actual(?:<[^()]*>)?\\s*\\(\\s*[\"'`]$")
var mockBefore = regexp.MustCompile("\\b(?:jest|vi|vitest|mock|td|proxyquire)\\b[\\w.<>]*\\s*\\(\\s*(?:import\\s*\\(\\s*)?[\"'`]$")

// importedAt is how a statement imports the path at position. Candidates with the same name ask for the same path in turn.
func (document *mentionDocument) importedAt(position int) importKind {
	if known := document.lastImport; known.asked && known.position == position {
		return known.kind
	}
	kind := document.readImportAt(position)
	document.lastImport = importAnswer{asked: true, position: position, kind: kind}
	return kind
}

type importAnswer struct {
	asked    bool
	position int
	kind     importKind
}

func (document *mentionDocument) readImportAt(position int) importKind {
	near := document.text[max(0, position-60):position]
	if near == "" || strings.IndexByte("\"'`", near[len(near)-1]) < 0 {
		return notImported
	}
	// Few strings follow a keyword or a call, which is where a path is imported.
	statement := strings.TrimRight(near[:len(near)-1], " \t\r\n")
	for _, keyword := range [...]string{"from", "import"} {
		if before, ends := strings.CutSuffix(statement, keyword); ends {
			if before == "" || !isNameByte(before[len(before)-1]) {
				return moduleImport
			}
			return notImported
		}
	}
	if !strings.HasSuffix(statement, "(") {
		return notImported
	}
	switch {
	case strings.Contains(near, "Actual") && actualBefore.MatchString(near):
		return moduleImport
	case mockBefore.MatchString(near):
		return mockedImport
	case importBefore.MatchString(near):
		return moduleImport
	}
	return notImported
}

var joinedArguments = regexp.MustCompile(`\b(?:join|resolve)\s*\(([^()\[\]]*)["']$`)
var quotedText = regexp.MustCompile(`["']([\w./@~-]+)["']\s*,`)

// joinedFolders reads path.join(root, 'src', 'ts', 'index.tsx') as the folders before its last argument.
func (document *mentionDocument) joinedFolders(position int) string {
	if position == 0 || document.kind != scriptMentions || document.text[position-1] != '\'' && document.text[position-1] != '"' {
		return ""
	}
	near := document.text[max(0, position-200):position]
	if !strings.Contains(near, "join") && !strings.Contains(near, "resolve") {
		return ""
	}
	call := joinedArguments.FindStringSubmatch(near)
	if call == nil {
		return ""
	}
	var folders strings.Builder
	for _, argument := range quotedText.FindAllStringSubmatch(call[1], -1) {
		folders.WriteString(strings.Trim(argument[1], "/") + "/")
	}
	return folders.String()
}

var testFile = regexp.MustCompile(`\.(?:test|spec)\.|(?:^|/)__tests__/|_test\.\w+$`)

// isNameByte is whether the character can be in a name, as `\w` has it.
func isNameByte(character byte) bool { return character != '-' && wordBytes[character] }

func isTestFile(file string) bool {
	return (strings.Contains(file, "test") || strings.Contains(file, "spec")) && testFile.MatchString(file)
}

var schemeBefore = regexp.MustCompile("[\"'`]([a-z][a-z0-9+-]*):$")

// rootFolder is how Jest writes the folder of the project in a path.
const rootFolder = "<rootDir>"

// withoutScheme reads resource://shop/lib/errors.mjs as shop/lib/errors.mjs. What the web serves is not of the project.
func (document *mentionDocument) withoutScheme(reference pathReference) pathReference {
	if path, fromRoot := strings.CutPrefix(reference.path, "/"); fromRoot && strings.HasSuffix(document.text[:reference.start], rootFolder) {
		reference.path, reference.start = path, reference.start-len(rootFolder)
		return reference
	}
	if !strings.HasPrefix(reference.path, "//") {
		return reference
	}
	scheme := schemeBefore.FindStringSubmatch(document.text[max(0, reference.start-30):reference.start])
	if scheme != nil && !strings.HasPrefix(scheme[1], "http") && !strings.HasPrefix(scheme[1], "ws") && scheme[1] != "ftp" {
		reference.path, reference.ownScheme = strings.TrimLeft(reference.path, "/"), true
	}
	return reference
}

// holdsMarkup is false for plain scripts, where `<!--` is only ever part of a string.
func (document *mentionDocument) holdsMarkup() bool {
	return document.kind != scriptMentions || sharedmisc.IsImporterFile(document.file)
}

func (document *mentionDocument) isCoffeeScript() bool {
	return strings.HasSuffix(document.file, ".coffee")
}

// namesLoader is whether the text runs the file as a webpack loader: import text from '!price-loader!./prices.yaml'.
func (document *mentionDocument) namesLoader(candidate *mentionCandidate, from, to int) bool {
	if document.kind != scriptMentions || !candidate.distinctive || from == 0 || to >= len(document.text) || document.text[from:to] != candidate.stem {
		return false
	}
	if document.text[to] == '!' {
		return strings.IndexByte("\"'`!", document.text[from-1]) >= 0
	}
	// The configuration also says in which folders of the project its loaders are.
	return ruleLoader.MatchString(document.before(from)) && strings.Contains(document.text, "resolveLoader")
}

// ruleLoader is before the name of a loader in `loader: 'locales-loader'` or `use: ['locales-loader']`.
var ruleLoader = regexp.MustCompile("\\b(?:loader\\s*:|use\\s*:\\s*(?:\\[[^\\]{}]*)?)\\s*[\"'`]$")

// refersTo is whether the path means the candidate and not another file.
func (document *mentionDocument) refersTo(candidate *mentionCandidate, reference pathReference) bool {
	if strings.HasPrefix(reference.path, "//") || document.beforeLineNumber(reference.end) {
		return false
	}
	relative := strings.HasPrefix(reference.path, ".")
	if relative && document.kind == scriptMentions && document.followsLoader(reference.start) {
		return document.isRelativePathOf(candidate, reference.path)
	}
	if relative && reference.importing == moduleImport && document.kind == scriptMentions {
		// The scan resolves these. What it missed is in syntax it cannot read, such as export Name from './name'.
		return document.isRelativePathOf(candidate, reference.path) &&
			(document.search.unscanned[document.file] || toolScript.MatchString(document.file) || fromBefore.MatchString(document.text[max(0, reference.start-20):reference.start]))
	}
	name := nodepath.Posix.Basename(reference.path)
	if slices.Contains(candidate.names, name) {
		return document.refersToFile(candidate, reference, relative)
	}
	if document.kind == configMentions && strings.HasPrefix(name, candidate.stem+".") && !sourceExtensionAtEnd.MatchString(name) {
		// A handler such as build/lambda/resize.handler is a module and the export to call.
		reference.path = strings.TrimSuffix(reference.path, strings.TrimPrefix(name, candidate.stem))
		return exportName.MatchString(strings.TrimPrefix(name, candidate.stem)) && document.refersToModule(candidate, reference, relative)
	}
	return document.refersToModule(candidate, reference, relative)
}

// loaderBefore is a bundler's loader in front of the path of an import, such as `web-worker:./sum` or `raw-loader!./sum`.
var loaderBefore = regexp.MustCompile("[\"'`](?:[\\w-]+:|[\\w!?=&.,/-]*!)$")

func (document *mentionDocument) followsLoader(position int) bool {
	return position > 0 && strings.IndexByte(":!", document.text[position-1]) >= 0 && loaderBefore.MatchString(document.text[max(0, position-60):position])
}

func (document *mentionDocument) isRelativePathOf(candidate *mentionCandidate, path string) bool {
	full := nodepath.Posix.Join(document.folder, path)
	return full == candidate.module && !candidate.sharesModule ||
		nodepath.Posix.Dirname(full) == candidate.folder && slices.Contains(candidate.names, nodepath.Posix.Basename(full))
}

var sourceExtensionAtEnd = regexp.MustCompile(`\.[cm]?[jt]sx?$`)
var exportName = regexp.MustCompile(`^\.[A-Za-z_]\w*$`)
var lineNumber = regexp.MustCompile(`^:\d`)

// beforeLineNumber: `src/app.ts:12` is a location in a report.
func (document *mentionDocument) beforeLineNumber(end int) bool {
	return lineNumber.MatchString(document.text[end:min(len(document.text), end+2)])
}

func (document *mentionDocument) refersToFile(candidate *mentionCandidate, reference pathReference, relative bool) bool {
	if document.kind == scriptMentions && !reference.ownScheme && !document.startsValue(reference.start) && !document.inCommand(reference.start) {
		return false
	}
	target := strings.TrimSuffix(candidate.file, nodepath.Posix.Basename(candidate.file)) + nodepath.Posix.Basename(reference.path)
	if resolved, exact := document.resolve(reference.path, candidate, target); resolved {
		return exact && (strings.Contains(strings.Trim(reference.path, "./"), "/") || document.standsAlone(reference))
	}
	if relative && !reference.joined {
		return false
	}
	// From a compiled script, path.join(__dirname, '..', …) climbs out of the build folder too.
	reference.path = strings.TrimLeft(reference.path, "./")
	segments := sharedSegments(reference.path, target)
	if inForeignFolders(reference.path, segments) {
		return false
	}
	if segments < 2 && document.inConfiguredFolder(candidate, reference) {
		return true
	}
	if segments < 2 {
		return !relative && (reference.ownScheme || candidate.distinctive && document.standsAlone(reference)) && document.isClosestMatch(candidate, 1)
	}
	if isTestFile(document.file) {
		// Tests write project files of their own, with the usual paths.
		return false
	}
	return maintanalysis.IsInside(candidate.file, document.folder) || document.isClosestMatch(candidate, segments)
}

// variableFolder is before a file name that is joined to a folder in a variable: `${stubs}/`, stubs + '/' or
// path.join(stubs, '.
var variableFolder = regexp.MustCompile("(?:\\}|\\+\\s*[\"'`]|\\b(?:join|resolve)\\s*\\(\\s*[A-Za-z]\\w*\\s*,\\s*[\"'])$")

// inConfiguredFolder is whether the configuration of a bundler joins the name of the file to a folder in a variable, as
// an alias or an entry does, and the candidate is in a folder that the configuration writes.
func (document *mentionDocument) inConfiguredFolder(candidate *mentionCandidate, reference pathReference) bool {
	return isBundlerConfig(document.file) &&
		strings.TrimPrefix(reference.path, "/") == nodepath.Posix.Basename(candidate.file) &&
		reference.end < len(document.text) && strings.IndexByte("\"'`", document.text[reference.end]) >= 0 &&
		variableFolder.MatchString(document.before(reference.start)) && document.namesFolder(candidate)
}

func (document *mentionDocument) refersToModule(candidate *mentionCandidate, reference pathReference, relative bool) bool {
	if candidate.sharesModule {
		return false
	}
	if document.followsFilled(reference) {
		// `${name}/lib/wrappers/useCart`: enough folders set it apart from an address.
		segments := sharedSegments(reference.path, candidate.module)
		return segments > 2 && segments == strings.Count(reference.path, "/") && document.isClosestMatch(candidate, segments)
	}
	// ClojureScript writes a script of the project from the root of its classpath, with a leading slash, and follows
	// it with `:refer`, which is no key.
	inClojure := clojureScript.MatchString(document.file) && document.inRequireVector(reference)
	if inClojure {
		reference.path = strings.TrimPrefix(reference.path, "/")
	}
	if !document.isWholeValue(reference) || strings.HasPrefix(reference.path, "/") || !inClojure && document.isPlainKey(reference) {
		return false
	}
	if !strings.Contains(strings.Trim(reference.path, "./"), "/") {
		if document.isCoffeeScript() && reference.importing == moduleImport {
			// The scan does not read CoffeeScript, which often imports from a root folder of the bundler.
			return reference.path == candidate.stem && candidate.distinctive
		}
		return reference.path == candidate.stem && candidate.distinctive && document.kind != documentMentions &&
			listStart.MatchString(listKey(document.before(reference.start-1))) && document.namesFolder(candidate)
	}
	if candidate.stem == "index" {
		reference.path = strings.TrimSuffix(reference.path, "/index")
	}
	if candidate.stem == "index" && reference.importing != moduleImport && !folderIsPackage.MatchString(document.file) {
		// Elsewhere a folder is the files in it and not its index.
		return false
	}
	if resolved, exact := document.resolve(reference.path, candidate, candidate.module); resolved {
		return exact
	}
	if relative {
		return false
	}
	segments := sharedSegments(reference.path, candidate.module)
	if segments < 2 || inForeignFolders(reference.path, segments) || !document.isClosestMatch(candidate, segments) ||
		reference.importing == moduleImport && !isProjectAlias(strings.Split(reference.path, "/"), segments, candidate) {
		return false
	}
	return candidate.distinctive || reference.importing == moduleImport || document.kind == configMentions || segments > 2 ||
		isBundlerConfig(document.file)
}

var clojureScript = regexp.MustCompile(`\.clj[sc]$`)

var requireOption = regexp.MustCompile(`^"\s+:(?:as|refer|default|rename)\b`)

// inRequireVector is `["/components/menu" :refer [Menu]]`. Elsewhere a string with a leading slash is an address.
func (document *mentionDocument) inRequireVector(reference pathReference) bool {
	return strings.HasSuffix(document.text[:reference.start], `["`) &&
		requireOption.MatchString(document.text[reference.end:min(len(document.text), reference.end+20)])
}

var folderIsPackage = regexp.MustCompile(`(?:^|/)(?:package|[tj]sconfig[\w.-]*)\.json$`)

// scopedAliasSegments is how much of `@site/src/widgets/Card` has to match before `@site` reads as an alias of this
// project and not as the scope of a package.
const scopedAliasSegments = 3

// isProjectAlias is whether the segments an import has in common with the candidate are all of its path, but for the
// alias in front. Otherwise it is a module of a package that has a similar folder.
func isProjectAlias(written []string, matched int, candidate *mentionCandidate) bool {
	if matched == len(written) {
		return true
	}
	if matched < len(written)-1 {
		return false
	}
	alias := written[0]
	folders := strings.Split(candidate.module, "/")
	named := len(alias) > 1 && len(folders) > matched && folders[len(folders)-1-matched] == alias[1:]
	return alias == "@" || alias == "~" || alias == "#" || named || matched >= scopedAliasSegments
}

// maxForeignFolders: a build puts files below a folder or two of its own. A path with more is of another project.
const maxForeignFolders = 2

func inForeignFolders(path string, matched int) bool {
	return len(strings.Split(strings.Trim(path, "/"), "/"))-matched > maxForeignFolders
}

// isPlainKey: a key such as a package in a dependency list is a name and not a path. Settings written in JavaScript do
// switch plugins on by their path, as in 'core/bounce': true.
func (document *mentionDocument) isPlainKey(reference pathReference) bool {
	return (document.kind != scriptMentions || !strings.Contains(reference.path, "/")) &&
		keyEnd.MatchString(document.text[reference.end:min(len(document.text), reference.end+4)])
}

var keyEnd = regexp.MustCompile(`^["']\s*:`)

// resolve reads the path from the folder of its document and then from each folder above it, as tools started there
// do. exact is whether the first file found is the candidate, which target names in the form the path uses. A test
// often has the path of what it tests, so the document itself is not a match.
func (document *mentionDocument) resolve(path string, candidate *mentionCandidate, target string) (resolved bool, exact bool) {
	path = strings.TrimLeft(path, "/")
	files := document.search.moduleFiles[nodepath.Posix.Basename(candidate.module)]
	holdsPath := func(file string) bool { return strings.Contains(file, path) }
	if isNormal(path) && !holdsPath(target) && !slices.ContainsFunc(files, holdsPath) {
		// The path stays as it is below each folder, so it is of none of the files.
		return false, false
	}
	for folder := document.folder; ; folder = nodepath.Posix.Dirname(folder) {
		full := nodepath.Posix.Join(folder, path)
		if full == target {
			return true, true
		}
		if slices.ContainsFunc(files, func(file string) bool {
			return file != document.file && (file == full || rootunused.ModulePath(file) == full)
		}) {
			return true, false
		}
		if folder == "." || folder == "/" {
			return false, false
		}
	}
}

// sharedSegments counts the last segments two paths have in common.
func sharedSegments(path string, target string) int {
	written, wanted := strings.Split(path, "/"), strings.Split(target, "/")
	count := 0
	for count < len(written) && count < len(wanted) && written[len(written)-1-count] == wanted[len(wanted)-1-count] {
		count++
	}
	return count
}

// isClosestMatch is whether the candidate is the one script nearest to the document of those that end in the same
// segments. Copies at the same distance leave it open which one is meant.
func (document *mentionDocument) isClosestMatch(candidate *mentionCandidate, segments int) bool {
	distance := sharedFolders(document.file, candidate.file)
	for _, file := range document.search.moduleFiles[nodepath.Posix.Basename(candidate.module)] {
		if file != candidate.file && file != document.file && sharedSegments(rootunused.ModulePath(file), candidate.module) >= segments && sharedFolders(document.file, file) >= distance {
			return false
		}
	}
	return true
}

func sharedFolders(first, second string) int {
	left, right := strings.Split(first, "/"), strings.Split(second, "/")
	count := 0
	for count < len(left)-1 && count < len(right)-1 && left[count] == right[count] {
		count++
	}
	return count
}

// standsAlone: a bare file name in a script has to be a whole string, or `worker.js` could be a property.
func (document *mentionDocument) standsAlone(reference pathReference) bool {
	return document.kind != scriptMentions || document.isQuoted(reference)
}

// startsValue is whether a string, or the part of it after a filled in name, starts at position. A path further into a
// text is a message.
func (document *mentionDocument) startsValue(position int) bool {
	return position > 0 && strings.IndexByte("\"'`}>", document.text[position-1]) >= 0
}

// followsFilled is whether the path is the end of a template string, right after a filled in value.
func (document *mentionDocument) followsFilled(reference pathReference) bool {
	return document.kind == scriptMentions && strings.HasPrefix(reference.path, "/") && reference.start > 0 && document.text[reference.start-1] == '}' &&
		reference.end < len(document.text) && document.text[reference.end] == '`'
}

func (document *mentionDocument) isQuoted(reference pathReference) bool {
	return reference.start > 0 && reference.end < len(document.text) &&
		strings.IndexByte("\"'`", document.text[reference.start-1]) >= 0 &&
		strings.IndexByte("\"'`?#", document.text[reference.end]) >= 0
}

// isWholeValue is whether the path is all of a string, or of an unquoted value of a configuration.
func (document *mentionDocument) isWholeValue(reference pathReference) bool {
	if document.kind != configMentions {
		return document.isQuoted(reference)
	}
	return (reference.start == 0 || strings.IndexByte("\"' \t\n:=[", document.text[reference.start-1]) >= 0) &&
		(reference.end == len(document.text) || strings.IndexByte("\"' \t\r\n,]", document.text[reference.end]) >= 0)
}

// listStart is the bracket of a list, not of a property such as operations["name"].
var listStart = regexp.MustCompile(`(?:^|[^\w\])])\[$`)

var importLine = regexp.MustCompile("\\bfrom\\s*[\"']|^\\s*import\\b[^(]*$|\\brequire\\s*\\(")

// folderEnd is the end of a string, or a name filled in after the folder.
var folderEnd = regexp.MustCompile("^/?(?:[\"'`]|\\$\\{)")

// namesFolder is whether the document also writes the candidate's folder in a string: a list of names and the folder
// they are loaded from.
func (document *mentionDocument) namesFolder(candidate *mentionCandidate) bool {
	folder := nodepath.Posix.Basename(nodepath.Posix.Dirname(candidate.module))
	if folder == "." || document.kind == templateMentions {
		return false
	}
	for from := 0; ; {
		index := strings.Index(document.text[from:], folder)
		if index < 0 {
			return false
		}
		start := from + index
		from = start + len(folder)
		if start > 0 && from < len(document.text) && strings.IndexByte("\"'`/", document.text[start-1]) >= 0 &&
			folderEnd.MatchString(document.text[from:min(len(document.text), from+3)]) && !document.inComment(start) &&
			!importLine.MatchString(document.lineBefore(start)) {
			return true
		}
	}
}

func (document *mentionDocument) lineBefore(position int) string {
	return document.text[strings.LastIndexByte(document.text[:position], '\n')+1 : position]
}

// inComment reads only the line of the position, which finds line comments and starred blocks.
func (document *mentionDocument) inComment(position int) bool {
	return document.opensComment(document.lineBefore(position))
}

// opensComment is whether what follows this start of a line is in a comment.
func (document *mentionDocument) opensComment(line string) bool {
	start := strings.TrimSpace(line)
	if document.holdsMarkup() && strings.Contains(line, "<!--") || strings.Contains(line, "{{!") || strings.Contains(line, "<%#") {
		return true
	}
	if strings.HasPrefix(start, "//") || strings.HasPrefix(start, "/*") || start == "*" || strings.HasPrefix(start, "* ") || strings.Contains(line, " // ") {
		return true
	}
	return (document.kind == configMentions || document.isCoffeeScript()) && (strings.HasPrefix(start, "#") || strings.Contains(line, " # "))
}

var runnerBefore = regexp.MustCompile(`(?:^|[\s"'` + "`" + `;&|(])(?:node|nodejs|bun|deno|tsx|ts-node|babel-node|npx|pnpx|bunx|k6|mocha|jest|vitest|playwright|electron|zx)(?:\s+[\w@./:=-]+)*\s+(?:\./)?$`)

func (document *mentionDocument) inCommand(position int) bool {
	line := document.lineBefore(position)
	return !strings.HasPrefix(strings.TrimSpace(line), "#") && runnerBefore.MatchString(line)
}

var exclusionKey = regexp.MustCompile(`(?i)(?:ignore|exclu|skip|omit|coverage|suppress|except|deny|external)[\w-]*["']?\s*(?:[:=(]|=>)\s*(?:new\s+Set\()?\[?$`)
var compiledOrLinted = regexp.MustCompile(`["']?(?:files|include)["']?\s*:\s*\[?$`)
var compilerOrLinter = regexp.MustCompile(`(?i)eslint|tsconfig|jsconfig|oxlint|biome|prettier|stylelint`)

var workspaceList = regexp.MustCompile(`["'](?:workspaces|packages)["']\s*:\s*\[$`)

// inExclusion is whether the path is negated or in a list of files a tool leaves alone, compiles or lints, or of the
// folders that are packages of a workspace.
func (document *mentionDocument) inExclusion(position int) bool {
	before := strings.TrimRight(document.before(position), "\"'`")
	if strings.HasSuffix(before, "!") {
		return true
	}
	key := listKey(before)
	if exclusionKey.MatchString(key) {
		return true
	}
	// A long list has its key further back than was read.
	if name := nodepath.Posix.Basename(document.file); name == "package.json" {
		return workspaceList.MatchString(key) || !strings.ContainsAny(before, ":{")
	} else if !compilerOrLinter.MatchString(name) {
		return false
	}
	return compiledOrLinted.MatchString(key) || !strings.ContainsAny(key, ":=[(")
}

// listKey is the text up to where the list or value at the end of before starts: an open bracket, or the YAML line
// the dashes are below.
func listKey(before string) string {
	depth := 0
	for position := len(before) - 1; position >= 0; position-- {
		switch before[position] {
		case ']', '}':
			depth++
		case '{':
			depth--
			if depth < 0 {
				return ""
			}
		case '[':
			if depth--; depth < 0 {
				return before[:position+1]
			}
		}
	}
	lines := strings.Split(before, "\n")
	if !strings.HasPrefix(strings.TrimSpace(lines[len(lines)-1]), "-") {
		return strings.TrimRight(lines[len(lines)-1], " \t")
	}
	for _, line := range slices.Backward(lines[:len(lines)-1]) {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "-") && !strings.HasPrefix(trimmed, "#") {
			return trimmed
		}
	}
	return ""
}

var tagBefore = regexp.MustCompile(`(?:<|\{\{[#/]?\s*(?:component\s+["'])?)((?:[\w-]+(?:::|/))*)$`)

// namesTag is whether a template renders the candidate by name: <UserCard>, <Admin::UserCard> or {{user-card}}.
func (document *mentionDocument) namesTag(candidate *mentionCandidate, start, end int) bool {
	word := document.text[start:end]
	if !candidate.distinctive || candidate.sharesModule || word != candidate.stem && word != pascalCase(candidate.stem) {
		return false
	}
	if before := strings.TrimRight(document.text[max(0, start-20):start], " "); before == "" || strings.IndexByte("<:/{#\"'", before[len(before)-1]) < 0 {
		return false
	}
	tag := tagBefore.FindStringSubmatch(document.text[max(0, start-120):start])
	if tag == nil {
		return false
	}
	namespace := strings.ToLower(componentWord.ReplaceAllString(strings.ReplaceAll(tag[1], "::", "/"), "$1-$2"))
	return strings.HasSuffix("/"+strings.ToLower(candidate.folder)+"/", "/"+namespace)
}

const maxFilledName = 80

// opensFilledName is whether ${, $(, #{ or #( ends at position.
func (document *mentionDocument) opensFilledName(position int) bool {
	character := document.text[position]
	return (character == '{' || character == '(') && position > 0 && (document.text[position-1] == '$' || document.text[position-1] == '#')
}

// checkFilledPaths is checkFilledPath for every name filled in, in a text without a word of any candidate.
func (document *mentionDocument) checkFilledPaths() {
	following := func(marker byte, from int) int {
		if next := strings.IndexByte(document.text[from:], marker); next >= 0 {
			return from + next
		}
		return len(document.text)
	}
	dollar, hash := following('$', 0), following('#', 0)
	for min(dollar, hash) < len(document.text)-1 {
		marker := min(dollar, hash)
		if document.opensFilledName(marker + 1) {
			document.checkFilledPath(marker + 1)
		}
		if marker == dollar {
			dollar = following('$', marker+1)
		} else {
			hash = following('#', marker+1)
		}
	}
}

// checkFilledPath reads a path with one name filled in, such as `./plugins/${name}.js` or webpack.$(ENV).js, and adds
// the candidates it can load.
func (document *mentionDocument) checkFilledPath(open int) {
	if document.kind == documentMentions {
		return
	}
	length := strings.IndexAny(document.text[open:min(len(document.text), open+maxFilledName)], "})\n")
	if length < 0 || document.text[open+length] == '\n' {
		return
	}
	document.addFilled(open-1, open+length+1)
}

var bundlerConfig = regexp.MustCompile(`(?i)(?:webpack|rspack|rollup|rolldown|tsdown|tsup|vite|esbuild|unbuild|parcel|gulpfile|gruntfile|build)[\w.-]*\.[cm]?[jt]s(?:on)?$`)

// bundlerWords are quicker to look for than the pattern is to match.
var bundlerWords = []string{"pack", "roll", "tsdown", "tsup", "vite", "build", "parcel", "gulpfile", "gruntfile"}

func isBundlerConfig(file string) bool {
	name := strings.ToLower(nodepath.Posix.Basename(file))
	return slices.ContainsFunc(bundlerWords, func(word string) bool { return strings.Contains(name, word) }) && bundlerConfig.MatchString(name)
}

// endsFolder is whether the text before position is a path that ends in a slash.
func (document *mentionDocument) endsFolder(position int) bool {
	return position > 1 && document.text[position-1] == '/' && isPathByte(document.text[position-2])
}

// checkEntryPattern reads a pattern such as src/jobs/*.ts in the configuration of a bundler, which lists its entries.
func (document *mentionDocument) checkEntryPattern(star int) {
	if document.endsFolder(star) &&
		(isBundlerConfig(document.file) || document.inGlobCall(star)) && !document.inExclusion(star) {
		document.addFilled(star, star+1)
	}
}

var globCallBefore = regexp.MustCompile("\\b(?:glob|globSync|globby|globbySync|fg|fastGlob)(?:\\.\\w+)?\\s*\\(\\s*(?:\\[[^\\]()]*)?[\"'`]$")

// looksFilesUp is whether a script can hold a call that takes a pattern. A test often only checks the files that it finds.
func (document *mentionDocument) looksFilesUp() bool {
	return document.kind == scriptMentions && (strings.Contains(document.text, "glob") || strings.Contains(document.text, "fg")) && !isTestFile(document.file)
}

// inGlobCall is whether the pattern at star is what a script looks files up with.
func (document *mentionDocument) inGlobCall(star int) bool {
	if !document.looksFilesUp() {
		return false
	}
	from, _ := document.pathAround(star, star)
	return globCallBefore.MatchString(document.before(from))
}

const maxExtensionList = 60

// tailsAt are the ends a pattern can have after its gap: index.{js,ts} is index.js and index.ts.
func (document *mentionDocument) tailsAt(after int) []string {
	_, to := document.pathAround(after, after)
	tail := document.text[after:to]
	if !strings.HasSuffix(tail, ".") || to == len(document.text) || document.text[to] != '{' {
		return []string{tail}
	}
	length := strings.IndexByte(document.text[to:min(len(document.text), to+maxExtensionList)], '}')
	if length < 0 {
		return nil
	}
	var tails []string
	for _, extension := range strings.Split(document.text[to+1:to+length], ",") {
		tails = append(tails, tail+strings.TrimSpace(extension))
	}
	return tails
}

// addFilled adds the candidates whose path is the text around a gap with a name in the gap.
func (document *mentionDocument) addFilled(marker, after int) {
	from, _ := document.pathAround(marker, marker)
	head := document.text[from:marker]
	tails := slices.DeleteFunc(document.tailsAt(after), func(tail string) bool { return !sourceExtensionAtEnd.MatchString(tail) })
	if len(tails) == 0 {
		document.addLoaded(marker)
		return
	}
	if !strings.Contains(head, "/") || head == "/" || document.inComment(from) {
		return
	}
	for _, candidate := range document.search.candidates {
		if candidate.file != document.file && !document.has(candidate) && slices.ContainsFunc(tails, func(tail string) bool { return document.fills(candidate, head, tail) }) {
			document.add(candidate, marker)
		}
	}
}

// opensJoin is whether a string ends at position and another value is added to it.
func (document *mentionDocument) opensJoin(position int) bool {
	if character := document.text[position]; character != '\'' && character != '"' || position == 0 || !isPathByte(document.text[position-1]) {
		return false
	}
	return strings.HasPrefix(strings.TrimLeft(document.text[position+1:min(len(document.text), position+4)], " "), "+")
}

// checkJoinedLoads is addLoaded for every string of a text without a word of any candidate.
func (document *mentionDocument) checkJoinedLoads() {
	if document.kind != scriptMentions || !strings.Contains(document.text, "require") {
		return
	}
	for quote := range document.joinedStrings() {
		document.addLoaded(quote)
	}
}

// addLoaded adds the candidates that a load with a computed end can take, such as require('../config/env.' + stage).
// The scan reads the loads of the project itself; this one is of a script that it leaves out, as those of a build.
func (document *mentionDocument) addLoaded(end int) {
	from, _ := document.pathAround(end, end)
	head := document.text[from:end]
	if document.kind != scriptMentions || !strings.HasPrefix(head, ".") || !strings.Contains(head, "/") ||
		document.importedAt(from) != moduleImport || document.inComment(from) {
		return
	}
	prefix := nodepath.Posix.Join(document.folder, head)
	if strings.HasSuffix(head, "/") {
		prefix += "/"
	}
	for _, candidate := range document.search.candidates {
		if candidate.file != document.file && !document.has(candidate) && strings.HasPrefix(candidate.file, strings.TrimPrefix(prefix, "./")) {
			document.add(candidate, end)
		}
	}
}

func (document *mentionDocument) fills(candidate *mentionCandidate, head, tail string) bool {
	for _, name := range candidate.names {
		file := nodepath.Posix.Join(candidate.folder, name)
		if !strings.HasSuffix(file, tail) {
			continue
		}
		for folder := document.folder; ; folder = nodepath.Posix.Dirname(folder) {
			prefix := nodepath.Posix.Join(folder, head)
			if strings.HasSuffix(head, "/") {
				prefix = strings.TrimSuffix(prefix, "/") + "/"
			}
			filled, inFolder := strings.CutPrefix(strings.TrimSuffix(file, tail), strings.TrimPrefix(prefix, "./"))
			if inFolder && filled != "" && !strings.Contains(filled, "/") {
				return true
			}
			if folder == "." || folder == "/" {
				break
			}
		}
	}
	return false
}
