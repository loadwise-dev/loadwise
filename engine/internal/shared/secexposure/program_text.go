// Port of lib/security/exposure/program-text.ts.
// "Does a project file mention X" scans shared by the rules that look for a library or a setting
// anywhere in the program. Each pattern reads every project source once per program.
package secexposure

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var dependencyPath = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")

// matchesByProgram and packageRootsByProgram are the TS WeakMaps keyed by program.
var (
	matchesByProgram      = rule.NewKey[map[*jsre.Regexp][]*ast.SourceFile]("secexposure.matchesByProgram")
	packageRootsByProgram = rule.NewKey[map[string]packageRootAnswer]("secexposure.packageRootsByProgram")
)

// packageRootAnswer is a `string | undefined` entry of the packageRootsByProgram map.
type packageRootAnswer struct {
	root string
	ok   bool
}

// The native program lists project sources itself; the TypeScript program lists every source.
func projectSources(program *compiler.Program) []*ast.SourceFile {
	sources := []*ast.SourceFile{}
	for _, file := range program.GetSourceFiles() {
		if !file.IsDeclarationFile && !dependencyPath.Test(file.FileName()) {
			sources = append(sources, file)
		}
	}
	return sources
}

// ProjectSourcesMatching is projectSourcesMatching: the project sources whose text matches pattern, which must be
// neither global nor sticky. The answer is kept per program and pattern (by the pattern value, as the TS Map is keyed
// by the RegExp object). The program must be one the engine is analysing.
func ProjectSourcesMatching(program *compiler.Program, pattern *jsre.Regexp) []*ast.SourceFile {
	byPattern := matchesByProgram.InProgram(rule.ProgramOf(program), func() map[*jsre.Regexp][]*ast.SourceFile {
		return map[*jsre.Regexp][]*ast.SourceFile{}
	})
	matching, known := byPattern[pattern]
	if !known {
		matching = []*ast.SourceFile{}
		for _, file := range projectSources(program) {
			if pattern.Test(file.Text()) {
				matching = append(matching, file)
			}
		}
		byPattern[pattern] = matching
	}
	return matching
}

func nearestPackageRoot(fileSystem vfs.FS, directory string, roots map[string]packageRootAnswer) (string, bool) {
	if known, cached := roots[directory]; cached {
		return known.root, known.ok
	}
	parent := tspath.GetDirectoryPath(directory)
	var answer packageRootAnswer
	switch {
	case fileSystem.FileExists(tspath.CombinePaths(directory, "package.json")):
		answer = packageRootAnswer{root: directory, ok: true}
	case parent != directory:
		answer.root, answer.ok = nearestPackageRoot(fileSystem, parent, roots)
	}
	roots[directory] = answer
	return answer.root, answer.ok
}

// PackageRootOf is packageRootOf: the folder of the nearest package.json above a file, so a monorepo package is judged
// on its own sources; ok is false when no folder above has one. The program must be one the engine is analysing.
func PackageRootOf(fileSystem vfs.FS, program *compiler.Program, fileName string) (root string, ok bool) {
	roots := packageRootsByProgram.InProgram(rule.ProgramOf(program), func() map[string]packageRootAnswer {
		return map[string]packageRootAnswer{}
	})
	return nearestPackageRoot(fileSystem, directoryOfFile(fileName), roots)
}
