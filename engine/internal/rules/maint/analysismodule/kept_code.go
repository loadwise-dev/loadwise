package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

const (
	unusedFolderCopyReason  = "The documentation says that this folder of unused code is only kept, and no file outside the folder imports from it."
	fixtureTextReason       = "A test names this sample file to open it, so it is input for the test and not a module to trim."
	scannedDefinitionReason = "Several files here hand their default export to a define function of the same package, which usually means that its tool finds them by scanning the folders. Check that tool before removing this file."
	documentedPathReason    = "The documentation of this published package imports its built modules by path, so people who install it can use this export without an import here."
)

var (
	unusedNamedFolder = regexp.MustCompile(`(?:^|/)_?unused/`)
	fixtureFolder     = regexp.MustCompile(`(?i)(?:^|/)(?:[\w-]+[-_])?_*fixtures?_*/`)
	writtenPath       = regexp.MustCompile("[\"'`]([\\w.@/-]+)[\"'`]")
	leadingDots       = regexp.MustCompile(`^(?:\.{0,2}/)+`)
	keptForReference  = regexp.MustCompile(`(?i)\bkept\s+(?:only\s+)?for\s+reference\b|\b(?:not|no\s+longer)\s+maintained\b|\bno\s+need\s+to\s+update\b`)
	partOfName        = regexp.MustCompile(`[\w-]\n|\n[\w-]|\n/\w`)
	importingLine     = regexp.MustCompile(`^\s*(?:import|export)\b|\bfrom\s*["']|\brequire\s*\(|\bimport\s*\(|\b(?:jest|vi)\.\w*(?:[mM]ock|Actual)\w*\s*\(`)
	builtFileName     = regexp.MustCompile("`" + `\$\{[\w.]+\}(\.[\w-]+\.[cm]?[jt]sx?)` + "`")
	definedDefault    = regexp.MustCompile(`(?m)^export\s+default\s+(define[A-Z]\w*)\s*[(<]`)
	namedImport       = regexp.MustCompile(`import\s*\{([^{}]*)\}\s*from\s*["']([^"'./][^"']*)["']`)
	// A component is imported where it is used, however it is defined.
	componentPackage = regexp.MustCompile(`^(?:@?vue\b|pinia\b|vue-)`)
	babelBuild       = regexp.MustCompile(`\bbabel\s+([^&|;]*)`)
)

// explainKeptCode gives context to findings in code that is there for something other than being imported: a copy
// put aside in an unused folder, sample files that tests open, and modules that a library documents by path.
func explainKeptCode(project scannedProject, inventory, files []string, usages []model.ModuleUsage, findings []*rule.Finding) {
	explainUnusedFolders(project, inventory, files, usages, findings)
	explainOpenedFixtures(project, inventory, files, usages, findings)
	explainSamplesBesideTests(project, files, findings)
	explainScannedDefinitions(project, inventory, findings)
	explainDocumentedPaths(project, inventory, findings)
}

func explainUnusedFolders(project scannedProject, inventory, files []string, usages []model.ModuleUsage, findings []*rule.Finding) {
	putAside := map[string]bool{}
	for _, finding := range findings {
		switch finding.RuleID() {
		case "unused-export", "unused-local-function", "unused-local-variable", "stray-console":
		default:
			continue
		}
		match := unusedNamedFolder.FindStringIndex(finding.File())
		if match == nil || finding.String("contextualReason") != "" {
			continue
		}
		folder := finding.File()[:match[1]-1]
		kept, known := putAside[folder]
		if !known {
			kept = !importedFromOutside(folder, files, usages) && documentedAsKept(project, inventory, folder)
			putAside[folder] = kept
		}
		if kept {
			hideUnused(finding, unusedFolderCopyReason)
		}
	}
}

func importedFromOutside(folder string, files []string, usages []model.ModuleUsage) bool {
	inside := func(file string) bool { return strings.HasPrefix(file, folder+"/") }
	imported, known := importedFiles(files, usages, inside)
	if !known {
		return true
	}
	for target := range imported {
		if inside(target) {
			return true
		}
	}
	return false
}

// importedFiles are the files that the others import. It is not known when a file could not be analyzed, because the
// usages then no longer line up with the files.
func importedFiles(files []string, usages []model.ModuleUsage, skipped func(string) bool) (imported map[string]bool, known bool) {
	if len(files) != len(usages) {
		return nil, false
	}
	imported = map[string]bool{}
	for position, usage := range usages {
		if skipped(files[position]) {
			continue
		}
		for _, item := range usage.Imports {
			imported[item.To] = true
		}
		for _, item := range usage.Reexports {
			imported[item.To] = true
		}
	}
	return imported, true
}

// documentedAsKept is whether a line of the documentation names the folder and says that it is no longer looked after.
// The name alone is no proof: a route or a command about unused things lives in such a folder too.
func documentedAsKept(project scannedProject, inventory []string, folder string) bool {
	return slices.ContainsFunc(inventory, func(file string) bool {
		if !isMarkdown(file) {
			return false
		}
		for line := range strings.SplitSeq(readSmallFile(project.fileSystem, project.root, file), "\n") {
			if namesFolder(line, folder) && keptForReference.MatchString(line) {
				return true
			}
		}
		return false
	})
}

// namesFolder is false for a longer path that only ends or starts with the folder.
func namesFolder(line, folder string) bool {
	before, after, found := strings.Cut(line, folder)
	return found && !strings.HasSuffix(strings.TrimSuffix(before, "./"), "/") && !partOfName.MatchString(before+"\n"+after)
}

func isMarkdown(file string) bool {
	return strings.HasSuffix(file, ".md") || strings.HasSuffix(file, ".mdx")
}

func explainOpenedFixtures(project scannedProject, inventory, files []string, usages []model.ModuleUsage, findings []*rule.Finding) {
	var samples []*rule.Finding
	for _, finding := range findings {
		switch finding.RuleID() {
		case "unused-export", "unused-local-function", "unused-local-variable":
			if finding.String("contextualReason") == "" && fixtureFolder.MatchString(finding.File()) {
				samples = append(samples, finding)
			}
		}
	}
	if len(samples) == 0 {
		return
	}
	// A fixture that code outside the fixtures imports is a module, and what it exports in vain can go.
	imported, known := importedFiles(files, usages, fixtureFolder.MatchString)
	if !known {
		return
	}
	packages := packageFolders(inventory)
	texts := pathsWrittenByTests(project, files, packages)
	opened := map[string]bool{}
	for _, finding := range samples {
		file := finding.File()
		isOpened, read := opened[file]
		if !read {
			isOpened = !imported[file] && slices.ContainsFunc(texts[fixturePackage(file, packages)], func(paths []string) bool { return opensFile(paths, file) })
			opened[file] = isOpened
		}
		if isOpened {
			hideUnused(finding, fixtureTextReason)
		}
	}
}

// explainSamplesBesideTests gives context to a sample file whose name the test in its folder puts together from a quoted
// word and an ending: "`${name}.input.ts`" with 'aliases' opens aliases.input.ts. A name written in one piece is found by
// the search for mentions.
func explainSamplesBesideTests(project scannedProject, files []string, findings []*rule.Finding) {
	samples := map[string][]*rule.Finding{}
	for _, finding := range findings {
		if finding.RuleID() == "unreferenced-file" && finding.String("contextualReason") == "" {
			folder := nodepath.Posix.Dirname(finding.File())
			samples[folder] = append(samples[folder], finding)
		}
	}
	for _, test := range files {
		beside := samples[nodepath.Posix.Dirname(test)]
		if len(beside) == 0 || !liesInTests(project, test) {
			continue
		}
		text := readSmallFile(project.fileSystem, project.root, test)
		for _, ending := range builtFileName.FindAllStringSubmatch(text, -1) {
			hideNamedSamples(beside, text, ending[1])
		}
	}
}

// hideNamedSamples hides the samples whose name without ending appears quoted in the test's text.
func hideNamedSamples(samples []*rule.Finding, text, ending string) {
	for _, sample := range samples {
		word, matches := strings.CutSuffix(nodepath.Posix.Basename(sample.File()), ending)
		if matches && (strings.Contains(text, "'"+word+"'") || strings.Contains(text, `"`+word+`"`)) {
			hideUnused(sample, fixtureTextReason)
		}
	}
}

// explainScannedDefinitions gives context to unreferenced files that belong to a tool with files of its own, such as
// `export default defineField({...})`. One such file alone may as well be forgotten.
func explainScannedDefinitions(project scannedProject, inventory []string, findings []*rule.Finding) {
	type owner struct{ folder, definer string }
	var packages map[string]bool
	defined := map[owner][]*rule.Finding{}
	for _, finding := range findings {
		if finding.RuleID() != "unreferenced-file" || finding.String("contextualReason") != "" {
			continue
		}
		definer := definingPackage(readSmallFile(project.fileSystem, project.root, finding.File()))
		if definer == "" {
			continue
		}
		if packages == nil {
			packages = packageFolders(inventory)
		}
		key := owner{packageFolderOf(finding.File(), packages), definer}
		defined[key] = append(defined[key], finding)
	}
	for _, files := range defined {
		if len(files) < 2 {
			continue
		}
		for _, finding := range files {
			hideUnused(finding, scannedDefinitionReason)
		}
	}
}

// definingPackage is the package whose define function makes the default export of a file, "" without one.
func definingPackage(text string) string {
	defined := definedDefault.FindStringSubmatch(text)
	if defined == nil {
		return ""
	}
	for _, statement := range namedImport.FindAllStringSubmatch(text, -1) {
		names := strings.FieldsFunc(statement[1], func(character rune) bool {
			return character == ',' || character == ' ' || character == '\n' || character == '\r' || character == '\t'
		})
		if slices.Contains(names, defined[1]) && !componentPackage.MatchString(statement[2]) {
			return statement[2]
		}
	}
	return ""
}

func liesInTests(project scannedProject, file string) bool {
	return sharedmisc.TestPathKindInProject(project.fileSystem, platformJoin(project.root, file), func(string) string { return file }) != sharedmisc.TestPathNone
}

// fixturePackage is the package that a fixture belongs to. A manifest inside the fixtures is a sample too.
func fixturePackage(file string, packages map[string]bool) string {
	folder := fixtureFolder.FindStringIndex(file)
	return packageFolderOf(file[:folder[1]-1], packages)
}

// opensFile is whether the quoted paths of one test lead to the file: `../fixtures/a.ts`, or `a.ts` beside the name of
// its folder. A bare file name says too little, because names such as index.ts are everywhere.
func opensFile(paths []string, file string) bool {
	folder := nodepath.Posix.Basename(nodepath.Posix.Dirname(file))
	namesFile, namesParent := false, false
	for _, path := range paths {
		switch {
		case fixtureFolder.MatchString(path) && strings.HasSuffix("/"+file, "/"+path):
			return true
		case path == nodepath.Posix.Basename(file):
			namesFile = true
		case nodepath.Posix.Basename(path) == folder:
			namesParent = true
		}
	}
	return namesFile && namesParent
}

// pathsWrittenByTests are, for each test of a package, the quoted paths outside an import or a module mock, without
// leading dots.
func pathsWrittenByTests(project scannedProject, files []string, packages map[string]bool) map[string][][]string {
	texts := map[string][][]string{}
	for _, file := range files {
		if fixtureFolder.MatchString(file) || !liesInTests(project, file) {
			continue
		}
		var paths []string
		for line := range strings.SplitSeq(readSmallFile(project.fileSystem, project.root, file), "\n") {
			if importingLine.MatchString(line) {
				continue
			}
			for _, match := range writtenPath.FindAllStringSubmatch(line, -1) {
				paths = append(paths, strings.TrimSuffix(leadingDots.ReplaceAllString(match[1], ""), "/"))
			}
		}
		if len(paths) > 0 {
			folder := packageFolderOf(file, packages)
			texts[folder] = append(texts[folder], paths)
		}
	}
	return texts
}

func explainDocumentedPaths(project scannedProject, inventory []string, findings []*rule.Finding) {
	var packages map[string]bool
	published := map[string]string{}
	for _, finding := range findings {
		if finding.RuleID() != "unused-export" || finding.String("contextualReason") != "" {
			continue
		}
		if packages == nil {
			packages = packageFolders(inventory)
		}
		folder := packageFolderOf(finding.File(), packages)
		sources, read := published[folder]
		if !read {
			sources = documentedSourceFolder(project, inventory, folder)
			published[folder] = sources
		}
		if sources != "" && strings.HasPrefix(finding.File(), sources+"/") {
			hideUnused(finding, documentedPathReason)
		}
	}
}

// documentedSourceFolder is the folder that a published package without an export map compiles file by file with
// Babel, when its documentation imports from the output. It is "" otherwise.
func documentedSourceFolder(project scannedProject, inventory []string, folder string) string {
	manifest := project.readConfig(nodepath.Posix.Join(folder, "package.json"))
	name, _ := valueOf(manifest, "name").(string)
	if name == "" || valueOf(manifest, "private") == true || valueOf(manifest, "version") == nil || valueOf(manifest, "exports") != nil {
		return ""
	}
	scripts, _ := asJSONObject(valueOf(manifest, "scripts"))
	if scripts == nil {
		return ""
	}
	for key := range scripts.Keys() {
		command, _ := valueOf(scripts, key).(string)
		source, output := babelFolders(command)
		if source != "" && documentsImportsOf(project, inventory, folder, name+"/"+output+"/") {
			return nodepath.Posix.Join(folder, source)
		}
	}
	return ""
}

// babelFolders reads `babel src/js --out-dir lib/js`.
func babelFolders(command string) (source, output string) {
	match := babelBuild.FindStringSubmatch(command)
	if match == nil {
		return "", ""
	}
	words := strings.Fields(match[1])
	for index := 0; index < len(words); index++ {
		switch word := words[index]; {
		case (word == "--out-dir" || word == "-d") && index+1 < len(words):
			output = nodepath.Posix.Join(words[index+1])
			index++
		case !strings.HasPrefix(word, "-") && source == "":
			source = nodepath.Posix.Join(word)
		}
	}
	if output == "" {
		return "", ""
	}
	return source, output
}

func documentsImportsOf(project scannedProject, inventory []string, folder, specifier string) bool {
	return slices.ContainsFunc(inventory, func(file string) bool {
		if !isMarkdown(file) || folder != "." && !strings.HasPrefix(file, folder+"/") {
			return false
		}
		text := readSmallFile(project.fileSystem, project.root, file)
		return strings.Contains(text, "'"+specifier) || strings.Contains(text, `"`+specifier)
	})
}
