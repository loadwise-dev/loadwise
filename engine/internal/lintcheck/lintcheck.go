// Package lintcheck holds the two source checks the Go engine's gates stand on, run over the packages the engine
// binary links (`go list -deps ./cmd/loadwise-engine`): no direct file system or working directory access outside the
// engine's own file system (decision D12), and no remaining rule.NotPorted call. The checks only read source; the
// package is not linked into the binary.
package lintcheck

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// ModulePath is the Go module of the engine; only its packages are checked.
	ModulePath = "github.com/loadwise-dev/loadwise/engine"
	// BinaryPackage is the package whose dependency list is the engine's code.
	BinaryPackage = "./cmd/loadwise-engine"

	rulePackageSuffix = "/internal/rule"
	observedPackage   = ModulePath + "/internal/observed"
	listTimeout       = 300 * time.Second
)

// Package is one package of the binary's dependency list.
type Package struct {
	ImportPath string
	Dir        string
	GoFiles    []string
}

// Violation is one use of something a linked package must not use.
type Violation struct {
	File   string
	Line   int
	Symbol string
	Reason string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s:%d: %s: %s", filepath.ToSlash(v.File), v.Line, v.Symbol, v.Reason)
}

// forbiddenCalls are the functions that read the working directory or the disk behind the engine file system's back
// (decision D12 and playbook section 6). The value is the reason.
var forbiddenCalls = map[string]string{
	"os.Getwd":                   "use Scan.CurrentDirectory",
	"os.Executable":              "the package root comes from the request",
	"os.ReadFile":                "read through Context.FS()",
	"os.Open":                    "read through Context.FS()",
	"os.ReadDir":                 "list through Context.FS()",
	"os.Stat":                    "probe through Context.FS()",
	"os.Lstat":                   "probe through Context.FS()",
	"io/ioutil.ReadFile":         "read through Context.FS()",
	"io/ioutil.ReadDir":          "list through Context.FS()",
	"path/filepath.Abs":          "resolve against Scan.CurrentDirectory (tspath.ResolvePath)",
	"path/filepath.Walk":         "list through Context.FS()",
	"path/filepath.WalkDir":      "list through Context.FS()",
	"path/filepath.Glob":         "list through Context.FS()",
	"path/filepath.EvalSymlinks": "use FileSystem.Realpath",
	// internal/observed has the same functions for the packages that may read the disk; they read it all the same.
	observedPackage + ".ReadFile":     "read through Context.FS()",
	observedPackage + ".Open":         "read through Context.FS()",
	observedPackage + ".ReadDir":      "list through Context.FS()",
	observedPackage + ".Stat":         "probe through Context.FS()",
	observedPackage + ".Lstat":        "probe through Context.FS()",
	observedPackage + ".Glob":         "list through Context.FS()",
	observedPackage + ".EvalSymlinks": "use FileSystem.Realpath",
}

// notPortedCall is the call a skeleton function panics with.
const notPortedCall = "rule.NotPorted"

// directDiskPackages are the packages, with their subpackages, that work outside a scan session and so have no
// Context.FS: the engine's own file system, the command, what plans a check or writes its result, and the scans the
// command runs by itself. Rules and shared code of a session are not in the list.
var directDiskPackages = []string{
	"/cmd/loadwise-engine",
	"/internal/agentcmd",
	"/internal/agentinit",
	"/internal/agentreview",
	"/internal/changes",
	"/internal/checkrun",
	"/internal/depscan",
	"/internal/edithook",
	"/internal/editorserver",
	"/internal/editorsetup",
	"/internal/engine",
	"/internal/finish",
	"/internal/fix",
	"/internal/fixhistory",
	"/internal/machine",
	"/internal/migrationscli",
	"/internal/observed",
	"/internal/plan",
	"/internal/polyglotcli",
	"/internal/privatedir",
	"/internal/replay",
	"/internal/tui",
	"/internal/watch",
	"/internal/rules/maint/polyglot",
	"/internal/rules/rel/contracts",
	"/internal/rules/rel/migrations",
	"/internal/secfiles",
	"/internal/shared/perfcore",
	"/internal/shared/system/fixwrite",
}

// allowedForbidden says whether a package or file may use the forbidden calls: directDiskPackages and the git runner.
func allowedForbidden(importPath string, fileName string) bool {
	for _, allowed := range directDiskPackages {
		if importPath == ModulePath+allowed || strings.HasPrefix(importPath, ModulePath+allowed+"/") {
			return true
		}
	}
	return strings.HasSuffix(importPath, "/internal/shared/system") && strings.HasPrefix(filepath.Base(fileName), "git")
}

// Dependencies lists the module's packages the binary links. goBinary is the go command ("" for the one on PATH) and
// moduleDirectory the folder of go.mod.
func Dependencies(goBinary string, moduleDirectory string) ([]Package, error) {
	// The compiler has a nested import path but belongs to a separate module.
	linked, err := linkedPackages(goBinary, moduleDirectory)
	if err != nil {
		return nil, err
	}
	var packages []Package
	for _, pkg := range linked {
		if pkg.module == ModulePath && strings.HasPrefix(pkg.ImportPath, ModulePath+"/") {
			packages = append(packages, pkg.Package)
		}
	}
	return packages, nil
}

// linkedPackage is a package of the binary's dependency list with the module it comes from.
type linkedPackage struct {
	Package
	module string
}

// linkedPackages lists every package the binary links that is not part of the standard library.
func linkedPackages(goBinary string, moduleDirectory string) ([]linkedPackage, error) {
	if goBinary == "" {
		goBinary = "go"
	}
	deadline, cancel := context.WithTimeout(context.Background(), listTimeout)
	defer cancel()
	template := `{{if .Module}}{{.Module.Path}}{{"\t"}}{{.ImportPath}}{{"\t"}}{{.Dir}}{{"\t"}}{{join .GoFiles ","}}{{end}}`
	command := exec.CommandContext(deadline, goBinary, "list", "-deps", "-f", template, BinaryPackage)
	command.Dir = moduleDirectory
	var output, failure bytes.Buffer
	command.Stdout = &output
	command.Stderr = &failure
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("go list -deps %s: %w: %s", BinaryPackage, err, failure.String())
	}
	var packages []linkedPackage
	for line := range strings.SplitSeq(strings.TrimSpace(output.String()), "\n") {
		fields := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(fields) != 4 {
			continue
		}
		var files []string
		if fields[3] != "" {
			files = strings.Split(fields[3], ",")
		}
		packages = append(packages, linkedPackage{Package: Package{ImportPath: fields[1], Dir: fields[2], GoFiles: files}, module: fields[0]})
	}
	return packages, nil
}

// Check scans the source of every package and returns the forbidden calls and the NotPorted calls, each sorted by
// file and line.
func Check(packages []Package) (forbidden []Violation, notPorted []Violation, err error) {
	for _, pkg := range packages {
		for _, name := range pkg.GoFiles {
			path := filepath.Join(pkg.Dir, name)
			source, readFailure := os.ReadFile(path)
			if readFailure != nil {
				return nil, nil, readFailure
			}
			found, scanFailure := ScanSource(path, source, pkg.ImportPath)
			if scanFailure != nil {
				return nil, nil, scanFailure
			}
			forbidden, notPorted = appendByKind(forbidden, notPorted, found)
		}
	}
	sortViolations(forbidden)
	sortViolations(notPorted)
	return forbidden, notPorted, nil
}

// appendByKind adds each violation to the list of its kind.
func appendByKind(forbidden, notPorted, found []Violation) ([]Violation, []Violation) {
	for _, violation := range found {
		if violation.Symbol == notPortedCall {
			notPorted = append(notPorted, violation)
		} else {
			forbidden = append(forbidden, violation)
		}
	}
	return forbidden, notPorted
}

func sortViolations(violations []Violation) {
	sort.Slice(violations, func(left int, right int) bool {
		if violations[left].File != violations[right].File {
			return violations[left].File < violations[right].File
		}
		return violations[left].Line < violations[right].Line
	})
}

// ScanSource finds the forbidden and NotPorted calls in one file of the package importPath. A NotPorted call inside
// the rule package itself is its definition and is not reported.
func ScanSource(path string, source []byte, importPath string) ([]Violation, error) {
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	imports := map[string]string{}
	for _, spec := range file.Imports {
		importedPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(importedPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		imports[name] = importedPath
	}
	forbiddenHere := !allowedForbidden(importPath, path)
	inRulePackage := strings.HasSuffix(importPath, rulePackageSuffix)
	var violations []Violation
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if !ok {
			return true
		}
		importedPath, imported := imports[qualifier.Name]
		if !imported {
			return true
		}
		symbol := importedPath + "." + selector.Sel.Name
		line := fileSet.Position(selector.Pos()).Line
		if reason, bad := forbiddenCalls[symbol]; bad && forbiddenHere {
			violations = append(violations, Violation{File: path, Line: line, Symbol: qualifier.Name + "." + selector.Sel.Name, Reason: reason})
		}
		if strings.HasSuffix(importedPath, rulePackageSuffix) && selector.Sel.Name == "NotPorted" && !inRulePackage {
			violations = append(violations, Violation{File: path, Line: line, Symbol: notPortedCall, Reason: "the function is not ported"})
		}
		return true
	})
	return violations, nil
}
