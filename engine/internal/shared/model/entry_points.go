package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// OperatorScripts are files that runbooks and container commands name, split by how strong the evidence is.
type OperatorScripts struct {
	Commands     *jskit.Set[string]
	Mentions     *jskit.Set[string]
	ConfiguredBy map[string]string
	// RuntimeImports names exports consumed directly by deployment tools.
	RuntimeImports []ModuleImport
}

// EntryPoints is what the scan learned about which files tools, frameworks or people run without importing them.
type EntryPoints struct {
	IsEntryPoint           func(file string) bool
	IsExecutableEntryPoint func(file string) bool
	IsToolingFile          func(file string) bool
	IsPrivateApplication   func(file string) bool
	// FrameworkExports lists the names loaded by a framework for entries
	// where it does not consume the entire module.
	FrameworkExports  map[string][]string
	OperatorScripts   OperatorScripts
	SiblingUsages     []ModuleImport
	WorkspacePackages *jskit.Map[string, string]
	// WorkspaceEntries is nil when the TypeScript field is undefined.
	WorkspaceEntries *jskit.Map[string, string]
}
