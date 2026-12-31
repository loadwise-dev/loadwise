package maintanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SourceReading is what the checks of one source file share: the words of its text and its nodes in source order.
// Each check would otherwise search the text and walk the whole tree again. One goroutine uses a reading at a time.
type SourceReading struct {
	Source *ast.SourceFile
	marks  TextMarks
	// marked is set once marks holds the words of the text.
	marked bool
	// nodes and kinds are parallel, so a check passes over the kinds it does not want without touching their nodes.
	nodes []*ast.Node
	kinds []ast.Kind
	// walked is set once nodes holds the tree.
	walked bool
}

// ReadSource is a reading of a source file. It searches the text and walks the tree when a check first asks.
func ReadSource(source *ast.SourceFile) *SourceReading {
	return &SourceReading{Source: source}
}

// largestKeptWalk bounds the lists a reused reading keeps, so one huge file does not hold its memory until the end.
const largestKeptWalk = 1 << 16

// Release lets go of the source and its tree. Lists of an ordinary size are kept, so the reading can take another
// Source without growing them again.
func (reading *SourceReading) Release() {
	if cap(reading.nodes) > largestKeptWalk {
		reading.nodes, reading.kinds = nil, nil
	}
	clear(reading.nodes)
	reading.nodes, reading.kinds = reading.nodes[:0], reading.kinds[:0]
	reading.Source, reading.marked, reading.walked = nil, false, false
}

// Mentions says whether the text contains any of the wanted words.
func (reading *SourceReading) Mentions(wanted TextMarks) bool {
	if !reading.marked {
		reading.marks, reading.marked = TextMarksOf(reading.Source.Text()), true
	}
	return reading.marks.Has(wanted)
}

// Kinds is a set of node kinds.
type Kinds [ast.KindCount]bool

// KindsOf is the set of the given kinds.
func KindsOf(kinds ...ast.Kind) *Kinds {
	set := &Kinds{}
	for _, kind := range kinds {
		set[kind] = true
	}
	return set
}

// EveryKind is the set of all kinds.
func EveryKind() *Kinds {
	set := &Kinds{}
	for kind := range set {
		set[kind] = true
	}
	return set
}

// EachNode visits every node of the wanted kinds in the order of WalkNodes over the whole file.
func (reading *SourceReading) EachNode(wanted *Kinds, visit func(node *ast.Node)) {
	if !reading.walked {
		tsx.ForEachDescendant(reading.Source.AsNode(), func(node *ast.Node) {
			reading.nodes = append(reading.nodes, node)
			reading.kinds = append(reading.kinds, node.Kind)
		})
		reading.walked = true
	}
	for index, kind := range reading.kinds {
		if wanted[kind] {
			visit(reading.nodes[index])
		}
	}
}

// EslintDisabledLines is EslintDisabledLines that skips a file whose text names no directive.
func (reading *SourceReading) EslintDisabledLines(rules []string, includeOxlint bool) func(line int) bool {
	if !reading.Mentions(MarkEslint) && !(includeOxlint && reading.Mentions(MarkOxlint)) {
		return func(int) bool { return false }
	}
	return EslintDisabledLines(reading.Source, rules, includeOxlint)
}
