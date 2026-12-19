// Port of lib/maintainability/types/entry-points.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// OperatorScripts are files that runbooks and container commands name, split by how strong the evidence is.
type OperatorScripts struct {
	Commands *jskit.Set[string]
	Mentions *jskit.Set[string]
}

// EntryPoints is what the scan learned about which files tools, frameworks or people run without importing them.
type EntryPoints struct {
	IsEntryPoint           func(file string) bool
	IsExecutableEntryPoint func(file string) bool
	IsToolingFile          func(file string) bool
	IsPrivateApplication   func(file string) bool
	OperatorScripts        OperatorScripts
	SiblingUsages          []ModuleImport
	WorkspacePackages      *jskit.Map[string, string]
	// WorkspaceEntries is nil when the TypeScript field is undefined.
	WorkspaceEntries *jskit.Map[string, string]
}
