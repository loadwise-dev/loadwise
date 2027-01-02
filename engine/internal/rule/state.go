package rule

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// Key names one piece of cached state, the counterpart of a module-level WeakMap or memo table in the TypeScript
// engine. Declare one per cache as a package variable:
//
//	var summaries = rule.NewKey[map[*ast.Node]*summary]("function-summaries")
//
// and read it where the TypeScript code reads the WeakMap: InFile for a cache keyed by source file, InProgram for one
// keyed by program or checker, InScan for a module-level table that outlives a program.
type Key[T any] struct {
	name string
}

func NewKey[T any](name string) *Key[T] {
	return &Key[T]{name: name}
}

// InFile returns the state of this file in this program, creating it on first use. A file context belongs to one
// goroutine, so the state needs no lock.
func (k *Key[T]) InFile(context *Context, create func() T) T {
	if known, ok := context.state[k]; ok {
		return known.(T)
	}
	created := create()
	if context.state == nil {
		context.state = map[any]any{}
	}
	context.state[k] = created
	return created
}

// InProgram returns the state of this program, creating it on first use. One goroutine analyses a program, so the
// state needs no lock; it is dropped with the program.
func (k *Key[T]) InProgram(program *Program, create func() T) T {
	if known, ok := program.state[k]; ok {
		return known.(T)
	}
	created := create()
	if program.state == nil {
		program.state = map[any]any{}
	}
	program.state[k] = created
	return created
}

// InScan returns state shared by every program of the scan. Programs run on different goroutines, so T must be safe
// for concurrent use (see Memo), and what it holds must not depend on which program asked first.
func (k *Key[T]) InScan(scan *Scan, create func() T) T {
	if scan.replayOf != nil {
		scan = scan.replayOf
	}
	if known, ok := scan.state.Load(k); ok {
		return known.(T)
	}
	stored, _ := scan.state.LoadOrStore(k, create())
	return stored.(T)
}

// Memo is a concurrent memo table for scan-level state. The compute function may run more than once for a key when
// two programs ask together, so it must be a pure function of the key.
type Memo[K comparable, V any] struct {
	values sync.Map
}

func (m *Memo[K, V]) Get(key K, compute func() V) V {
	if known, ok := m.values.Load(key); ok {
		return known.(V)
	}
	stored, _ := m.values.LoadOrStore(key, compute())
	return stored.(V)
}

// InChecker is InProgram for a cache the TypeScript engine keys by type checker (`WeakMap<TypeChecker, ...>`), read
// where only the checker is at hand.
func (k *Key[T]) InChecker(typeChecker *checker.Checker, create func() T) T {
	return k.InProgram(ProgramOfChecker(typeChecker), create)
}
