package analysismodule

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const (
	runCommandReason     = "A comment in this file gives the command that runs it by its path, so no import is expected."
	typeAssertionsReason = "This file only holds type assertions, which fail the type check when they do not hold, so no import of it is expected."
)

var (
	runCommandLine   = regexp.MustCompile(`(?m)^[ \t]*(?://|/?\*)(?:[^\n]*[ \t'"$>\x60])?(?:node|npx|tsx|ts-node|bun|deno run|zx|k6 run|jscodeshift)[ \t]([^\n]*)`)
	commandRunner    = regexp.MustCompile(`^(?:tsx|ts-node|zx|jscodeshift|run)$`)
	scriptWithSuffix = regexp.MustCompile(`\.[cm]?[jt]sx?$`)
	outputOption     = regexp.MustCompile(`^(?:>>?|--?o|--?out(?:put|file|-file|dir|-dir)?)$`)
	generatedFile    = regexp.MustCompile(`(?i)\b(?:auto-?)?generated\b|\bdo not edit\b`)
)

// selfDescribedReason reads what the file itself proves: its own run command, or nothing but type assertions.
func selfDescribedReason(project scannedProject, inventory map[string]bool, file string) string {
	text := readSmallFile(project.fileSystem, project.root, file)
	name := nodepath.Posix.Basename(file)
	if header := text[:min(len(text), commentedText)]; strings.Contains(header, name) && namesItsOwnCommand(header, file) {
		return runCommandReason
	}
	if !strings.HasSuffix(file, ".ts") || !assertionType.MatchString(text) || !underTypeScriptProject(inventory, file) {
		return ""
	}
	if source := project.parseScript(file); source != nil && holdsOnlyTypeAssertions(source) {
		return typeAssertionsReason
	}
	return ""
}

// namesItsOwnCommand is whether a comment has a runner that gets this file. A generated file names the command that writes
// it, which says nothing about its use.
func namesItsOwnCommand(header, file string) bool {
	return !generatedFile.MatchString(header) && slices.ContainsFunc(runCommandLine.FindAllStringSubmatch(header, -1), func(found []string) bool {
		return runsFile(strings.Fields(found[1]), file)
	})
}

// runsFile reads the words after a runner. Up to the file they can only be options with their values, other runners and
// scripts: any other word makes the line a sentence or the command of another tool.
func runsFile(words []string, file string) bool {
	previous := ""
	for _, word := range words {
		word = strings.Trim(word, "`'\"")
		isOption, afterOption := strings.HasPrefix(word, "-"), strings.HasPrefix(previous, "-")
		switch {
		case outputOption.MatchString(word):
			return false
		case scriptWithSuffix.MatchString(word) && !isOption:
			if isPathOf(word, file) {
				return true
			}
		case !isOption && !afterOption && !commandRunner.MatchString(word):
			return false
		}
		previous = word
	}
	return false
}

// isPathOf is whether the path, from some folder of the project, leads to the file.
func isPathOf(path, file string) bool {
	path = nodepath.Posix.Normalize(path)
	for strings.HasPrefix(path, "../") {
		path = strings.TrimPrefix(path, "../")
	}
	return path == file || strings.HasSuffix(file, "/"+path)
}

// `type Expect<T extends true> = T` is the usual way to make a type fail the check.
var assertionType = regexp.MustCompile(`\btype\s+(\w+)\s*<\s*\w+\s+extends\s+true\s*>`)

func underTypeScriptProject(inventory map[string]bool, file string) bool {
	for directory := nodepath.Posix.Dirname(file); ; directory = nodepath.Posix.Dirname(directory) {
		if inventory[nodepath.Posix.Join(directory, "tsconfig.json")] {
			return true
		}
		if directory == "." {
			return false
		}
	}
}

// holdsOnlyTypeAssertions is whether nothing can be imported and the assertion type is applied.
func holdsOnlyTypeAssertions(source *ast.SourceFile) bool {
	for _, statement := range source.Statements.Nodes {
		switch statement.Kind {
		case ast.KindImportDeclaration, ast.KindTypeAliasDeclaration, ast.KindInterfaceDeclaration:
		default:
			return false
		}
	}
	if offersExports(source) {
		return false
	}
	name := assertionType.FindStringSubmatch(source.Text())
	return name != nil && strings.Count(source.Text(), name[1]+"<") > 1
}
