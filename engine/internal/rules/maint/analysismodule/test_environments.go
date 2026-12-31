package analysismodule

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

var (
	jestTestFile    = regexp.MustCompile(`(?:[./](?:test|spec)|/__tests__/.+)\.[cm]?[jt]sx?$`)
	jestEnvironment = regexp.MustCompile(`(?m)^[ \t/*]*@jest-environment[ \t]+(\S+)`)
)

// testEnvironments are the modules that tests load with `@jest-environment ./path`. Jest reads that line only in the
// comment a test starts with, and resolves the path from the root of the package.
func testEnvironments(project scannedProject, files projectFiles) []model.ModuleImport {
	var known *jskit.Set[string]
	var packages map[string]bool
	var imports []model.ModuleImport
	for _, file := range files.jsFiles {
		if !jestTestFile.MatchString("/" + file) {
			continue
		}
		// The analysis keeps the text of every test it read, so asking the disk for its size would only cost time.
		text := readFile(project.fileSystem, platformJoin(project.root, file))
		if text == nil {
			continue
		}
		written := writtenTestEnvironment(*text)
		if written == "" {
			continue
		}
		if known == nil {
			known, packages = jskit.NewSet(files.jsFiles...), packageFolders(files.inventory)
		}
		if target := fromPackageRoot(file, written, packages, known); target != "" {
			imports = append(imports, model.ModuleImport{To: target, Names: model.ImportedNames{Names: []string{"default", "TestEnvironment"}}})
		}
	}
	return imports
}

// writtenTestEnvironment is the path the first comment of a test names as its environment.
func writtenTestEnvironment(text string) string {
	text = strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))
	if !strings.HasPrefix(text, "/*") {
		return ""
	}
	comment, _, closed := strings.Cut(text, "*/")
	if !closed {
		return ""
	}
	match := jestEnvironment.FindStringSubmatch(comment)
	if match == nil {
		return ""
	}
	written := strings.TrimPrefix(match[1], "<rootDir>/")
	if written == match[1] && !strings.HasPrefix(written, "./") {
		// Any other name is that of an installed package.
		return ""
	}
	return written
}

// fromPackageRoot is the source file a path names from the nearest package around the importer that has it.
func fromPackageRoot(importer, written string, packages map[string]bool, known *jskit.Set[string]) string {
	for folder := path.Dir(importer); ; folder = path.Dir(folder) {
		if packages[folder] || folder == "." {
			if file := moduleFile(path.Join(folder, written), known); file != "" {
				return file
			}
		}
		if folder == "." {
			return ""
		}
	}
}

// moduleFile is the source file that the path of a module names. The path may leave out the extension or name a folder
// with an index file.
func moduleFile(module string, known *jskit.Set[string]) string {
	if known.Has(module) {
		return module
	}
	for _, stem := range []string{module, module + "/index"} {
		for _, extension := range sourceExtensions {
			if known.Has(stem + extension) {
				return stem + extension
			}
		}
	}
	return ""
}
