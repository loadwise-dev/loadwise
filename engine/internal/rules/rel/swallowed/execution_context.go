package swallowed

import (
	"regexp"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

// TODO(shared): mirrors lib/shared/analysis/execution-context.ts (testPathKind, testPathKindInProject, isGeneratedPath
// and the project walks behind them); move to its helper unit.

var (
	testFilePattern            = regexp.MustCompile(`(?i)[.-](?:i?(?:spec|test)|int-spec|test-d)\.[cm]?[jt]sx?$`)
	testDirectoryPattern       = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|specs?|__tests__|integration-tests?|test-d|type-tests|dtslint)/`)
	testFixturePattern         = regexp.MustCompile(`(?i)(?:^|/)(?:fixtures?|__fixtures__|__mocks__|__stories__|stories)/`)
	testHelperDirectoryPattern = regexp.MustCompile(`(?i)(?:^|/)(?:(?:[\w-]+-)?(?:test-utils|evals?)|sandbox|evaluations?)/`)
	nestedFixtureDirectory     = regexp.MustCompile(`(?i)(?:^|/)(?:fixtures?|__fixtures__|__tests__|__mocks__)/`)
	qualityWorkspaceRole       = regexp.MustCompile(`(?i)(?:^|/)(quality/(?:testing|environments)(?:/` + javaScriptDot + `*)?)$`)
	testHelperFilePattern      = regexp.MustCompile(`(?i)(?:^(?:vitest\.[^/]+\.setup|jest\.setup|playwright(?:-ct)?\.(?:config|setup))|(?:^|[._-])test[-_.]?(?:helpers?|utils?|setup|fixtures?))\.[cm]?[jt]sx?$`)
	e2eFilePattern             = regexp.MustCompile(`(?i)[.-](?:ie2e|e2e(?:-ee|-spec|-test)?|cy)\.[cm]?[jt]sx?$`)
	e2eDirectoryPattern        = regexp.MustCompile(`(?i)(?:^|/)(?:e2e|cypress|playwright)/`)
	generatedName              = regexp.MustCompile(`(?i)(?:^|/)(?:__generated__|generated)/|(?:^|\.)(?:generated|gen)\.[cm]?[jt]sx?$|\.min\.js$`)
)

var projectMarkers = []string{"package.json", "tsconfig.json", "jsconfig.json", ".git"}

// testPathKind mirrors testPathKind: it classifies a path relative to its project, so ancestor directories do not
// influence the result. The kind is "" where TypeScript returns undefined.
func testPathKind(file string) string {
	normalized := normalizeSlashes(file)
	base := baseName(normalized)
	switch {
	case javaScriptMatch(testFixturePattern, normalized):
		return "fixture"
	case javaScriptMatch(testHelperDirectoryPattern, normalized) || javaScriptMatch(testHelperFilePattern, base):
		return "helper"
	case javaScriptMatch(e2eFilePattern, base) || javaScriptMatch(e2eDirectoryPattern, normalized):
		return "e2e"
	case javaScriptMatch(testFilePattern, base):
		return "test-file"
	case javaScriptMatch(testDirectoryPattern, normalized):
		return "test-directory"
	}
	return ""
}

// isGeneratedPath mirrors isGeneratedPath.
func isGeneratedPath(fileName string) bool {
	return javaScriptMatch(generatedName, normalizeSlashes(fileName))
}

// normalizeSlashes is normalizeSlashes of lib/shared/system/posix-path.ts.
func normalizeSlashes(file string) string {
	return strings.ReplaceAll(file, "\\", "/")
}

// testPathKindInProject mirrors testPathKindInProject(file) without its relativeToScan argument, which this rule never
// passes.
func testPathKindInProject(context *rule.Context, file string) string {
	if !isAbsolutePath(file) {
		return testPathKind(file)
	}
	return projectPathsOf(context).workspaceScopeKind(file)
}

// workspaceScopeKind mirrors workspaceScopeForFile(fileName).testKind.
func (paths *projectPaths) workspaceScopeKind(fileName string) string {
	projectRoot := paths.findPackageRoot(parentDirectory(fileName))
	root := ""
	prefix := ""
	if projectRoot != "" {
		root = paths.workspaceProjectRoot(projectRoot)
		prefix = paths.workspacePackagePrefix(root)
	}
	scopedPath := prefix + baseName(fileName)
	if root != "" {
		scopedPath = prefix + rule.RelativePosix(root, fileName)
	}
	pathKind := testPathKind(scopedPath)
	if pathKind != "fixture" && javaScriptMatch(qualityWorkspaceRole, prefix) {
		return "helper"
	}
	return pathKind
}

// findPackageRoot mirrors findPackageRoot: the nearest directory holding a project marker, "" where TypeScript returns
// undefined.
func (paths *projectPaths) findPackageRoot(directory string) string {
	return paths.packageRoots.Get(directory, func() string {
		if paths.hasAnyMarker(directory, projectMarkers) {
			return directory
		}
		if paths.isTempRoot(directory) {
			return ""
		}
		if parent := parentDirectory(directory); parent != directory {
			return paths.findPackageRoot(parent)
		}
		return ""
	})
}

// ancestorHasManifest is `ancestorWithMarker(directory, ['package.json']) !== undefined`.
func (paths *projectPaths) ancestorHasManifest(directory string) bool {
	manifest := []string{"package.json"}
	for current := parentDirectory(directory); current != directory && !paths.isTempRoot(current); {
		if paths.hasAnyMarker(current, manifest) {
			return true
		}
		parent := parentDirectory(current)
		if parent == current {
			break
		}
		current = parent
	}
	return false
}

// workspaceProjectRoot mirrors workspaceProjectRoot: a config without a manifest is its own project unless its location
// supplies test ownership.
func (paths *projectPaths) workspaceProjectRoot(projectRoot string) string {
	return paths.workspaceRoots.Get(projectRoot, func() string {
		root := projectRoot
		for !paths.safeExists(joinPath(root, "package.json")) && !paths.safeExists(joinPath(root, ".git")) {
			parent := parentDirectory(root)
			outer := ""
			if parent != root {
				outer = paths.findPackageRoot(parent)
			}
			if outer == "" {
				root = projectRoot
				break
			}
			root = outer
		}
		if root == projectRoot {
			return root
		}
		configPath := rule.RelativePosix(root, projectRoot) + "/"
		suppliesTestOwnership := javaScriptMatch(nestedFixtureDirectory, configPath) ||
			javaScriptMatch(testDirectoryPattern, configPath) || javaScriptMatch(e2eDirectoryPattern, configPath)
		if _, declared := declaredHelperWorkspaceRole(root); !suppliesTestOwnership && !declared {
			return projectRoot
		}
		return root
	})
}

// declaredHelperWorkspaceRole mirrors declaredHelperWorkspaceRole. GAP: TypeScript reads the workspaces the enclosing
// monorepo declares (lib/shared/workspaces.ts: manifest, pnpm and lerna patterns, globs) for a package named like a
// test-helper workspace (test-utils, evals, sandbox, quality/testing); that is not ported, so no package is taken for
// a declared helper workspace.
func declaredHelperWorkspaceRole(directory string) (role string, declared bool) {
	return "", false
}

// workspacePackagePrefix mirrors workspacePackagePrefix: a package basename keeps roles such as test-utils and
// release-notes-generator visible.
func (paths *projectPaths) workspacePackagePrefix(root string) string {
	return paths.workspacePrefixes.Get(root, func() string {
		role, declared := declaredHelperWorkspaceRole(root)
		if !declared && paths.ancestorHasManifest(root) {
			role = baseName(root)
		}
		if role == "" {
			return ""
		}
		return role + "/"
	})
}
