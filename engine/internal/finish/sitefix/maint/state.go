package maint

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// fileState holds what the JavaScript caches in WeakMaps keyed by a syntax tree.
type fileState struct {
	mutex      sync.Mutex
	unused     fileUnusedAnchors
	isolated   isolatedState
	focused    *runnerEscapes
	hash       string
	boundaries map[*ast.Node]map[*ast.Node]bool
	// functions are the deep-control-flow and high-branch-complexity findings of the original file.
	functions []measuredFinding
	// declared are the names the file binds, for a fix that adds an import.
	declared declaredNames
	// text is the file's text as bytes, for the programs of duplicate fixes.
	textOnce sync.Once
	text     []byte
}

// projectState holds what one run reads once from the project.
type projectState struct {
	parameters parameterState
}

func (r *run) fileState(source *ast.SourceFile) *fileState {
	if state, ok := r.files.Load(source); ok {
		return state.(*fileState)
	}
	state, _ := r.files.LoadOrStore(source, &fileState{})
	return state.(*fileState)
}
