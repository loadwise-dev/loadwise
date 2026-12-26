package tsx

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

const kindSetWordBits = 64

// KindSet is a set of syntax kinds, the counterpart of a `new Set<SyntaxKind>([...])` a rule tests node kinds
// against. The zero value is empty; a set is not changed after NewKindSet returns it, so a package can keep one.
type KindSet struct {
	words [(int(ast.KindCount) + kindSetWordBits - 1) / kindSetWordBits]uint64
}

func NewKindSet(kinds ...ast.Kind) *KindSet {
	set := &KindSet{}
	for _, kind := range kinds {
		set.words[int(kind)/kindSetWordBits] |= 1 << (uint(kind) % kindSetWordBits)
	}
	return set
}

// Has is set.has(kind).
func (set *KindSet) Has(kind ast.Kind) bool {
	return set.words[int(kind)/kindSetWordBits]&(1<<(uint(kind)%kindSetWordBits)) != 0
}
