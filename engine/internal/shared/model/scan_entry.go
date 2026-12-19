package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// ScanEntry is ScanEntry of lib/performance/analysis/source-inputs.ts, hoisted here because the report context reads
// it. Config is the config file; Scope is the folder whose files it reports ("" when undefined); Companion marks a
// jsconfig that only adds the files the tsconfig did not already scan; ExcludedRoots is nil when undefined; Explicit
// marks a config file named on the command line, which is scanned exactly as it lists its files.
type ScanEntry struct {
	Config        string
	Scope         string
	Companion     bool
	ExcludedRoots *jskit.Set[string]
	Explicit      bool
}
