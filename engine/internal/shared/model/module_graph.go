package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

type ImportKind string

const (
	ImportKindEager    ImportKind = "eager"
	ImportKindDeferred ImportKind = "deferred"
)

// ModuleEdge is one import between two project files, as the graph rules see it.
type ModuleEdge struct {
	From   string
	To     string
	Line   int
	Column int
	// Kind is "" when the TypeScript field is undefined.
	Kind           ImportKind
	NestForwardRef bool
	ConstEnumNames []string
	// TypesOnly marks an import that loads the other file although this file reads no value from it.
	TypesOnly bool
}

// FolderBoundary is a folder whose files must not import from the listed folders.
type FolderBoundary struct {
	From     string
	Disallow []string
}

// ConstEnumExports are the names each file exports that are backed only by const enums.
type ConstEnumExports = *jskit.Map[string, []string]

// LocatedFinding is a graph finding, which always points at a location (file, line and column are set).
type LocatedFinding = *rule.Finding
