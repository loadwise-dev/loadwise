// Port of lib/performance/types/parallel-reads.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// ParallelReadGroup is one `parallelReads` policy group: a module and the named exports of it that may be started
// together.
type ParallelReadGroup struct {
	From    string
	Exports []string
}

// ParallelReadGroups are the validated groups, by module and then by exported name; a name can belong to several
// groups.
type ParallelReadGroups = *jskit.Map[string, *jskit.Map[string, *jskit.Set[*ParallelReadGroup]]]
