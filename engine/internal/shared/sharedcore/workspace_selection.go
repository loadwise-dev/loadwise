// Port of lib/shared/workspace-selection.ts.
package sharedcore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const workspaceBoundaryError = "Workspace packages must stay within the configured project."

var (
	pathSeparator = jsre.MustCompile(`[\\/]`, "")
	scopedPackage = jsre.MustCompile(`^@[^\\/]+\/[^\\/]+$`, "")
)

func workspaceBoundary(fileSystem vfs.FS, root string) func(filename string) bool {
	canonicalRoot := realTarget(fileSystem, root)
	results := map[string]bool{}
	return func(filename string) bool {
		if previous, known := results[filename]; known {
			return previous
		}
		contained := false
		caught(func() {
			// An unresolvable workspace entry cannot be classified as inside the root.
			contained = system.IsPathInsideOrEqual(canonicalRoot, realTarget(fileSystem, filename))
		})
		results[filename] = contained
		return contained
	}
}

func isExplicitPath(selector string) bool {
	if nodeIsAbsolute(selector) || selector == "." || selector == ".." {
		return true
	}
	return pathSeparator.Test(selector) && !scopedPackage.Test(selector)
}

type scopedWorkspaceOptions struct {
	caller         string
	candidates     []string
	withinBoundary func(filename string) bool
	readWorkspace  func(directory string) WorkspaceDirectory
}

func uniqueStrings(values ...string) []string {
	unique := jskit.NewSet(values...)
	return unique.Values()
}

func scopedWorkspaceDirectories(
	fileSystem vfs.FS,
	root string,
	selectors []string,
	options scopedWorkspaceOptions,
) []WorkspaceDirectory {
	caller, candidates, withinBoundary, readWorkspace := options.caller, options.candidates, options.withinBoundary, options.readWorkspace
	canonicalRoot := realTarget(fileSystem, root)
	selected := map[string]WorkspaceDirectory{}
	var names []WorkspaceDirectory
	namesLoaded := false
	namedWorkspaces := func() []WorkspaceDirectory {
		if !namesLoaded {
			names = []WorkspaceDirectory{}
			for _, candidate := range candidates {
				// Unreadable or malformed manifests cannot identify a workspace by name.
				caught(func() { names = append(names, readWorkspace(candidate)) })
			}
			namesLoaded = true
		}
		return names
	}
	for _, selector := range selectors {
		paths := uniqueStrings(nodeResolve(caller, selector), nodeResolve(root, selector))
		localPaths := []string{}
		for _, candidate := range paths {
			if system.IsPathInsideOrEqual(root, candidate) || system.IsPathInsideOrEqual(canonicalRoot, candidate) {
				localPaths = append(localPaths, candidate)
			}
		}
		containedPaths := []string{}
		for _, candidate := range localPaths {
			if withinBoundary(candidate) {
				containedPaths = append(containedPaths, candidate)
			}
		}
		leavesProject := len(localPaths) == 0 || len(containedPaths) != len(localPaths)
		explicitPath := isExplicitPath(selector)
		if explicitPath && leavesProject {
			throwError(workspaceBoundaryError)
		}
		requested := jskit.NewSet[string]()
		for _, candidate := range containedPaths {
			requested.Add(realTarget(fileSystem, candidate))
		}
		matches := []WorkspaceDirectory{}
		// The filter resolves every candidate before the map reads the first manifest.
		requestedCandidates := []string{}
		for _, candidate := range candidates {
			if requested.Has(realTarget(fileSystem, candidate)) {
				requestedCandidates = append(requestedCandidates, candidate)
			}
		}
		for _, candidate := range requestedCandidates {
			matches = append(matches, readWorkspace(candidate))
		}
		if !explicitPath {
			for _, workspace := range namedWorkspaces() {
				if workspace.Name == selector {
					matches = append(matches, workspace)
				}
			}
			if len(matches) == 0 {
				matches = append(matches, matchUnscopedName(namedWorkspaces(), selector)...)
			}
		}
		if len(matches) == 0 {
			if leavesProject {
				throwError(workspaceBoundaryError)
			}
			throwError(unmatchedWorkspaceMessage(selector, namedWorkspaces()))
		}
		for _, workspace := range matches {
			selected[workspace.Directory] = workspace
		}
	}
	result := []WorkspaceDirectory{}
	for _, candidate := range candidates {
		if workspace, found := selected[candidate]; found {
			result = append(result, workspace)
		}
	}
	return result
}

// realTarget is realTarget of lib/shared/system/real-target.ts on the scan's file system, so a job records every path
// it resolved as an input of its outcome; the TypeScript throws where this panics. A path that does not exist yet takes
// the real path of its parent and keeps its own name. The virtual file system has no lstat or readlink (decision D12),
// so a dangling symbolic link on the way is kept as named where the TypeScript follows it to its target.
func realTarget(fileSystem vfs.FS, filename string) string {
	if SafeExists(fileSystem, filename) {
		return system.NormalizeSlashes(fileSystem.Realpath(filename))
	}
	// Only a root is its own parent; one that does not exist is where the TypeScript rethrows the realpath error.
	trimmed := withoutTrailingSlashes(slashes(filename))
	if nodeDirname(trimmed) == trimmed {
		throwError("ENOENT: no such file or directory, realpath '" + filename + "'")
	}
	return nodeJoin(realTarget(fileSystem, nodeDirname(trimmed)), nodeBasename(trimmed))
}
