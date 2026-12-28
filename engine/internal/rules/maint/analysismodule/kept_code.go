package analysismodule

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

const (
	unusedFolderCopyReason = "The documentation says that this folder of unused code is only kept, and no file outside the folder imports from it."
	fixtureTextReason      = "A test names this sample file to open it, so it is input for the test and not a module to trim."
	documentedPathReason   = "The documentation of this published package imports its built modules by path, so people who install it can use this export without an import here."
)

var (
	unusedNamedFolder = regexp.MustCompile(`(?:^|/)_?unused/`)
	fixtureFolder     = regexp.MustCompile(`(?i)(?:^|/)(?:[\w-]+[-_])?_*fixtures?_*/`)
	writtenPath       = regexp.MustCompile("[\"'`]([\\w.@/-]+)[\"'`]")
	leadingDots       = regexp.MustCompile(`^(?:\.{0,2}/)+`)
	keptForReference  = regexp.MustCompile(`(?i)\bkept\s+(?:only\s+)?for\s+reference\b|\b(?:not|no\s+longer)\s+maintained\b|\bno\s+need\s+to\s+update\b`)
	partOfName        = regexp.MustCompile(`[\w-]\n|\n[\w-]|\n/\w`)
	importingLine     = regexp.MustCompile(`^\s*(?:import|export)\b|\bfrom\s*["']|\brequire\s*\(|\bimport\s*\(|\b(?:jest|vi)\.\w*(?:[mM]ock|Actual)\w*\s*\(`)
	babelBuild        = regexp.MustCompile(`\bbabel\s+([^&|;]*)`)
)

// explainKeptCode gives context to findings in code that is there for something other than being imported: a copy
// put aside in an unused folder, sample files that tests open, and modules that a library documents by path.
func explainKeptCode(project scannedProject, inventory, files []string, usages []model.ModuleUsage, findings []*rule.Finding) {
	explainUnusedFolders(project, inventory, files, usages, findings)
	explainOpenedFixtures(project, inventory, files, usages, findings)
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
		if fixtureFolder.MatchString(file) ||
			sharedmisc.TestPathKindInProject(project.fileSystem, platformJoin(project.root, file), func(string) string { return file }) == sharedmisc.TestPathNone {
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
