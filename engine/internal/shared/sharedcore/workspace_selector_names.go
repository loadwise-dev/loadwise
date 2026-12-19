// Port of lib/shared/workspace-selector-names.ts.
// Helpers for `--workspace <name>`: accept the unscoped form of a scoped package name and explain a
// selector that matches nothing.
package sharedcore

import (
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// namedWorkspace is `NamedWorkspace`; WorkspaceDirectory and everything embedding it qualify.
type namedWorkspace interface {
	workspaceName() string
	workspaceDirectory() string
}

const maxListedNames = 10

// unscopedMatchIndexes are the positions matchUnscopedName keeps.
func unscopedMatchIndexes[Workspace namedWorkspace](workspaces []Workspace, selector string) []int {
	scopedMatches := []int{}
	for index, workspace := range workspaces {
		name := workspace.workspaceName()
		if strings.HasPrefix(name, "@") && jskit.SliceFrom(name, jskit.IndexOf(name, "/")+1) == selector {
			scopedMatches = append(scopedMatches, index)
		}
	}
	if len(scopedMatches) == 1 {
		return scopedMatches
	}
	return []int{}
}

// `web` selects `@org/web` when it is the only package with that unscoped name.
func matchUnscopedName[Workspace namedWorkspace](workspaces []Workspace, selector string) []Workspace {
	matches := []Workspace{}
	for _, index := range unscopedMatchIndexes(workspaces, selector) {
		matches = append(matches, workspaces[index])
	}
	return matches
}

func unmatchedWorkspaceMessage[Workspace namedWorkspace](selector string, workspaces []Workspace) string {
	base := "--workspace " + selector + " matches no workspace package."
	names := []string{}
	seen := jskit.NewSet[string]()
	for _, workspace := range workspaces {
		name := workspace.workspaceName()
		if name != "" && !seen.Has(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}
	jskit.SortStable(names, jskit.LocaleCompare)
	if len(names) == 0 {
		return base
	}
	shown := strings.Join(names[:min(len(names), maxListedNames)], ", ")
	remaining := len(names) - maxListedNames
	available := shown
	if remaining > 0 {
		available = shown + " and " + strconv.Itoa(remaining) + " more"
	}
	return base + " Available: " + available + "." + system.DidYouMean(selector, names)
}
