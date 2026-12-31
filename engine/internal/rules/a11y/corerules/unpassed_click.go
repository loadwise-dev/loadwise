package corerules

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocus"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const unpassedClickReason = "The click only runs an optional prop of this component, and no use of the component found in the project outside tests and stories passes that prop, so clicking does nothing today. Check any use outside the project."

// clickableNonInteractive adds the one reason that needs the uses of the component in other files.
func clickableNonInteractive(element *template.MarkupElement, context *RuleContext) []*rule.Finding {
	findings := coreautofocus.ClickableNonInteractive(element, context)
	for _, finding := range findings {
		if finding.RuleID() == "a11y-clickable-non-interactive" && finding.String("contextualReason") == "" && noUsePassesClick(element, context) {
			finding.Set("contextualReason", unpassedClickReason)
		}
	}
	return findings
}

type unpassedClickKey struct{ owner coreautofocus.OwnerClick }

func noUsePassesClick(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if context.FileSystem == nil || !isAbsolutePath(document.SourcePath) {
		return false
	}
	owner := coreautofocus.OwnerClickOf(element, context)
	if owner == nil {
		return false
	}
	return document.Memo(unpassedClickKey{*owner}, func() any {
		file := tspath.NormalizePath(document.SourcePath)
		directory := nearestPackage(context.FileSystem, file)
		if directory == "" || mayServeOtherPackages(context.FileSystem, directory) {
			return false
		}
		return newClickCallers(*owner, file, directory, mostOwners).noneInProject(filesOfPackage(context.FileSystem, directory))
	}).(bool)
}

// How many components may hand the prop on, one to the next.
const mostOwners = 3

// clickCallers finds the uses of one component and asks whether any may pass the prop.
type clickCallers struct {
	coreautofocus.OwnerClick
	// file declares the component, directory holds its package.
	file, directory string
	// modules are the file's path without its ending, and its folder when the file is the folder's index.
	modules []string
	// specifier finds every string that may be the address of the file.
	specifier *regexp.Regexp
	// relayed are the index files that hand the default export on.
	relayed []string
	named   componentMentions
	// prop finds any mention of the prop, passed the attribute that hands it over.
	prop, passed *regexp.Regexp
	// namesake: another file declares a component of the same name. indirect: a source takes the name from an address
	// other than this file's, which may be a list of exports or the namesake.
	namesake, indirect bool
	// files are where the owners of an owner are looked for, up to so many steps.
	files *packageFiles
	steps int
}

func newClickCallers(owner coreautofocus.OwnerClick, file, directory string, steps int) *clickCallers {
	callers := &clickCallers{OwnerClick: owner, file: file, directory: directory, steps: steps, prop: regexp.MustCompile(`(?:^|[^\w$-])` + regexp.QuoteMeta(owner.Prop) + `(?:$|[^\w$-])`),
		passed: regexp.MustCompile(`\s(` + regexp.QuoteMeta(owner.Prop) + `)\s*=\s*\{`)}
	if owner.Component != "" {
		callers.named = newComponentMentions(owner.Component)
	}
	callers.alsoAt(file)
	return callers
}

// alsoAt adds a file whose exports stand for the component's.
func (callers *clickCallers) alsoAt(file string) {
	module := strings.TrimSuffix(file, path.Ext(file))
	callers.modules = append(callers.modules, module)
	if path.Base(module) == "index" {
		callers.modules = append(callers.modules, path.Dir(module))
	}
	var stems []string
	for _, module := range callers.modules {
		stems = append(stems, regexp.QuoteMeta(path.Base(module)))
	}
	callers.specifier = regexp.MustCompile("['\"`]((?:[^'\"`\\s]*/)?(?:" + strings.Join(stems, "|") + `)(?:\.[jt]sx?)?|\.{1,2}/?)` + "['\"`]")
}

// Files that render a component only to show or test it.
var trialFile = regexp.MustCompile(`\.stor(?:y|ies)\.|/(?:__tests__|__mocks__|__stories__)/`)

func (callers *clickCallers) noneInProject(files *packageFiles) bool {
	callers.files = files
	sources := files.sources()
	callers.followRelays(sources)
	total := 0
	for _, source := range sources {
		if !callers.mayName(source) || trialFile.MatchString(source.path) {
			continue
		}
		uses, proven := callers.usesIn(source)
		if !proven {
			return false
		}
		total += uses
	}
	if total == 0 || callers.namesake && callers.indirect {
		return false
	}
	return !callers.Named || !slices.ContainsFunc(sources, callers.lookedUpByName)
}

// A folder's index often hands a default export on: under the same default, or under the component's name.
var relayedDefault = regexp.MustCompile(`\bexport\s*\{\s*default\s*(?:as\s+([\w$]+)\s*)?\}\s*from\s*$`)
var exportsImported = regexp.MustCompile(`\bexport\s+default\s+([\w$]+)\s*;?\s*$`)

func (callers *clickCallers) followRelays(sources []packageSource) {
	if !callers.Default {
		return
	}
	for _, source := range sources {
		isIndex := strings.HasPrefix(path.Base(source.path), "index.")
		if source.path == callers.file || !callers.mayLeadHere(source) || !isIndex && !exportList.MatchString(source.text) {
			continue
		}
		local, named := callers.relays(source)
		callers.Named = callers.Named || named
		if local && isIndex {
			callers.relayed = append(callers.relayed, source.path)
		}
	}
	for _, relay := range callers.relayed {
		callers.alsoAt(relay)
	}
}

// relays tells whether the source hands the default export on as its own default, or under the component's name.
func (callers *clickCallers) relays(source packageSource) (asDefault, asNamed bool) {
	for _, found := range callers.specifier.FindAllStringSubmatchIndex(source.text, -1) {
		if !callers.leadHere(source.text[found[2]:found[3]], source.path) {
			continue
		}
		before := source.text[max(0, found[0]-longestImport):found[0]]
		if relayed := relayedDefault.FindStringSubmatch(before); relayed != nil {
			asDefault = asDefault || relayed[1] == ""
			asNamed = asNamed || relayed[1] != "" && relayed[1] == callers.Component
			continue
		}
		imported, exported := importedBefore.FindStringSubmatch(before), exportsImported.FindStringSubmatch(source.text)
		asDefault = asDefault || imported != nil && exported != nil && imported[1] == exported[1]
		asNamed = asNamed || imported != nil && imported[1] != "" && imported[1] == callers.Component && listsExport(source.text, imported[1])
	}
	return asDefault, asNamed
}

func (callers *clickCallers) usesIn(source packageSource) (uses int, proven bool) {
	if slices.Contains(callers.relayed, source.path) {
		return 0, true
	}
	if source.path == callers.file {
		if callers.Component == "" {
			return 0, true
		}
		return callers.usesWithoutProp(callers.named, source)
	}
	local := ""
	if callers.Default {
		if local, proven = callers.defaultImport(source); !proven {
			return 0, false
		}
	}
	if local != "" {
		mentions := callers.named
		if local != callers.Component {
			mentions = newComponentMentions(local)
		}
		if callers.exportsAgain(mentions, local, source) {
			return 0, false
		}
		return callers.usesWithoutProp(mentions, source)
	}
	if !callers.Named || !strings.Contains(source.text, callers.Component) || callers.importsNamesake(source) {
		return 0, true
	}
	if callers.named.defined.MatchString(source.text) {
		if callers.named.imported.MatchString(source.text) {
			// `import { Panel as BasePanel }` beside a Panel of its own, which wraps ours.
			return 0, false
		}
		// Another component of the name; whoever imports it by its own address is told apart from our callers.
		callers.namesake = true
		return 0, true
	}
	if callers.exportsAgain(callers.named, callers.Component, source) {
		return 0, false
	}
	if !callers.importsByAddress(source) {
		callers.indirect = true
	}
	return callers.usesWithoutProp(callers.named, source)
}

var importedBefore = regexp.MustCompile(`\bimport\s+(?:type\s+)?(?:([\w$]+)\s*,?\s*)?(\{[^{}]*\}|\*\s*as\s+[\w$]+)?\s*from\s*$`)
var exportedBefore = regexp.MustCompile(`\bexport\s*(?:type\s*)?(\{[^{}]*\}|\*)\s*from\s*$`)

// `const Chart = lazy(() => import('./Chart'))` is an import under that name.
var lazyBefore = regexp.MustCompile(`\b(?:const|let)\s+([\w$]+)\s*=\s*(?:React\.)?(?:lazy|dynamic)\(\s*\(\s*\)\s*=>\s*import\(\s*(?:/\*[^*]*\*/\s*)?$`)
var takesDefault = regexp.MustCompile(`\bdefault\b|^\*\s*as`)

// The most text an import statement takes before the address of its module.
const longestImport = 2000

// defaultImport is the name under which a source imports the file's default export, "" for none. proven is false when
// the file reaches it in another way, such as `require` or a list of exports.
func (callers *clickCallers) defaultImport(source packageSource) (local string, proven bool) {
	for _, found := range callers.specifier.FindAllStringSubmatchIndex(source.text, -1) {
		if !callers.leadHere(source.text[found[2]:found[3]], source.path) {
			continue
		}
		before := source.text[max(0, found[0]-longestImport):found[0]]
		if exported := exportedBefore.FindStringSubmatch(before); exported != nil && !takesDefault.MatchString(exported[1]) {
			continue
		}
		if relayed := relayedDefault.FindStringSubmatch(before); relayed != nil && relayed[1] == callers.Component && callers.Named {
			continue
		}
		imported := importedBefore.FindStringSubmatch(before)
		if lazy := lazyBefore.FindStringSubmatch(before); lazy != nil {
			imported = []string{lazy[0], lazy[1], ""}
		}
		if imported == nil || takesDefault.MatchString(imported[2]) || local != "" && imported[1] != "" {
			return "", false
		}
		local += imported[1]
	}
	return local, true
}

// mayName leaves out most sources of a package before anything in them is read closely.
func (callers *clickCallers) mayName(source packageSource) bool {
	return source.path == callers.file || callers.Named && strings.Contains(source.text, callers.Component) || callers.Default && callers.mayLeadHere(source)
}

// mayLeadHere is the cheap question before the addresses are read: an address ends with the file's or folder's name,
// except the short ones, such as `.` and `../index`, that lead to an index from the files in and under its folder.
func (callers *clickCallers) mayLeadHere(source packageSource) bool {
	return slices.ContainsFunc(callers.modules, func(module string) bool {
		if path.Base(module) != "index" {
			return strings.Contains(source.text, path.Base(module))
		}
		folder := path.Dir(module)
		return strings.HasPrefix(source.path, folder+"/")
	})
}

// An alias such as `@/`, `~/` or `$lib/` stands for a folder of the project.
var folderAlias = regexp.MustCompile(`^(?:[@~#$][\w-]*/|src/)`)

func (callers *clickCallers) leadHere(address, from string) bool {
	address = strings.TrimSuffix(address, path.Ext(path.Base(strings.TrimLeft(address, "./"))))
	if strings.HasPrefix(address, ".") {
		return slices.Contains(callers.modules, strings.TrimSuffix(tspath.NormalizePath(tspath.CombinePaths(path.Dir(from), address)), "/"))
	}
	rest := strings.TrimPrefix(folderAlias.ReplaceAllString(address, ""), "/")
	// `src/index` is where the project starts, not the index of some folder.
	return rest != "index" && strings.Contains(address, "/") && slices.ContainsFunc(callers.modules, func(module string) bool { return strings.HasSuffix(module, "/"+rest) })
}

// importsNamesake: the source takes a component of the same name from a library.
func (callers *clickCallers) importsNamesake(source packageSource) bool {
	imports := callers.named.imported.FindAllStringSubmatch(source.text, -1)
	return len(imports) > 0 && !slices.ContainsFunc(imports, func(imported []string) bool {
		return projectImport.MatchString(imported[1]) || callers.leadHere(imported[1], source.path) || callers.mayBeInFolder(imported[1])
	})
}

// handsNothingOn: the tag passes on an optional prop of its own component, which no owner passes in turn.
func (callers *clickCallers) handsNothingOn(source, file string, start, end int) bool {
	passed := callers.passed.FindAllStringSubmatchIndex(source[start:end], 2)
	if len(passed) != 1 || callers.steps == 0 {
		return false
	}
	owner := coreautofocus.OwnerPropAt(source, start+passed[0][2])
	return owner != nil && newClickCallers(*owner, file, callers.directory, callers.steps-1).noneInProject(callers.files)
}

// importsByAddress: the source takes the name from the component's own file.
func (callers *clickCallers) importsByAddress(source packageSource) bool {
	imports := callers.named.imported.FindAllStringSubmatch(source.text, -1)
	return len(imports) > 0 && !slices.ContainsFunc(imports, func(imported []string) bool { return !callers.leadHere(imported[1], source.path) })
}

// componentMentions are the forms in which a script names a component.
type componentMentions struct {
	callerPatterns
	// silent mentions neither render the component nor give it another name.
	silent, word *regexp.Regexp
	// openings are the starts of its tags, also of `<Table<Row> rows={rows} />`.
	openings *regexp.Regexp
	// exportedDefault finds the name, plain or wrapped, as the default export of a file.
	exportedDefault *regexp.Regexp
}

func newComponentMentions(name string) componentMentions {
	name = regexp.QuoteMeta(name)
	silent := regexp.MustCompile(
		`\bimport\s+(?:type\s+)?` + name + `\s*(?:,\s*\{[^{}]*\}\s*)?from\b|\bexport\s*\{[^{}]*\b` + name + `\b[^{}]*\}` +
			`|\bexport\s+default\s+(?:async\s+)?(?:function\s+|class\s+)?(?:(?:React\.)?(?:memo|forwardRef|observer)\(\s*)?` + name + `\b` +
			`|\bclass\s+` + name + `\b|\btypeof\s+` + name + `\b|\b` + name + `\.displayName\b|['"][\w\s./@-]*\b` + name + `\b[\w\s./@-]*['"]`)
	return componentMentions{newCallerPatterns(name, ""), silent, regexp.MustCompile(`\b` + name + `\b`), regexp.MustCompile(`<` + name + `(?:<[^<>]*(?:<[^<>]*>)?[^<>]*>)?[\s/>]`),
		regexp.MustCompile(`export\s+default\s+(?:(?:React\.)?(?:memo|forwardRef|observer)\(\s*)?` + name + `\b`)}
}

// usesWithoutProp counts the tags of the component in one source. proven is false when a tag may pass the prop, or when
// the name remains in a form that may render the component elsewhere.
func (callers *clickCallers) usesWithoutProp(mentions componentMentions, file packageSource) (uses int, proven bool) {
	source := withoutComments(markupComment.ReplaceAllString(file.text, " "))
	if mentions.renamed.MatchString(source) {
		return 0, false
	}
	var rest strings.Builder
	written := 0
	for _, tag := range mentions.openings.FindAllStringIndex(source, -1) {
		if tag[0] < written {
			// A tag inside an attribute of another one of the same component.
			return 0, false
		}
		// `useRef<Panel >()` names a type.
		if tag[0] > 0 && isWordByte(source[tag[0]-1]) {
			continue
		}
		// What follows the name and its types reads like a tag without them; its last byte may close the tag.
		end := tag[1] - 1 + tagLength(source[tag[1]-1:])
		if opening := source[tag[0]:end]; strings.Contains(opening, "...") || callers.prop.MatchString(opening) && !callers.handsNothingOn(source, file.path, tag[0], end) ||
			parentMayGiveClick(source, tag[0]) || callers.mayBeCloned(source, tag[0]) {
			return 0, false
		}
		uses++
		rest.WriteString(source[written:tag[0]])
		// The attributes of the tag may name the component too.
		rest.WriteString(source[tag[1]:end])
		written = end
	}
	rest.WriteString(source[written:])
	remaining := mentions.silent.ReplaceAllString(mentions.harmless.ReplaceAllString(rest.String(), " "), " ")
	return uses, !mentions.word.MatchString(remaining)
}
