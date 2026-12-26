package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// UnscannedLocation says where an existing file the scan does not include lies: `package` for an installed package
// outside the project, `project` for a project file the scan leaves out, such as build output, a declaration file or
// an exclusion.
type UnscannedLocation string

const (
	UnscannedLocationPackage UnscannedLocation = "package"
	UnscannedLocationProject UnscannedLocation = "project"
)

// SpecifierResolver resolves an import specifier to a project-relative file, or reports ok=false (undefined in
// TypeScript) when it leaves the scanned files. usageNode may be nil. onUnscannedTarget (may be nil) is called when the
// specifier resolved to an existing file that is not scanned.
type SpecifierResolver func(specifier string, containingFileAbsolute string, usageNode *ast.Node, onUnscannedTarget func(location UnscannedLocation)) (string, bool)

// ModuleResolver is a resolver that can also say which compiler options apply to a project file.
type ModuleResolver struct {
	Resolve SpecifierResolver
	// OptionsFor returns nil when no options apply (undefined in TypeScript).
	OptionsFor func(filename string) *core.CompilerOptions
	// AliasOptionsFor is OptionsFor with the default aliases of the file's framework added; nil means OptionsFor.
	AliasOptionsFor func(filename string) *core.CompilerOptions
}
