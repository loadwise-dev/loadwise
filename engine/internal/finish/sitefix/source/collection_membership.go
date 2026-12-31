package source

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Repeated includes() calls on one array become a Set.

var plainChainRest = regexp.MustCompile(`^\.[A-Za-z0-9_$.]+$`)

type membershipCallSite struct {
	call, receiver, root, name *ast.Node
}

func membershipCall(node *ast.Node) *membershipCallSite {
	if node.Kind != ast.KindCallExpression || ast.IsOptionalChain(node) ||
		node.Expression().Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	access := node.Expression()
	receiver, name := access.Expression(), access.Name()
	if name.Text() != "includes" || len(node.Arguments()) != 1 {
		return nil
	}
	if receiver.Kind != ast.KindIdentifier && receiver.Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	root := plainChainRoot(receiver)
	if root == nil {
		return nil
	}
	return &membershipCallSite{call: node, receiver: receiver, root: root, name: name}
}

// calleeCall is the innermost call whose callee contains the reported position.
func calleeCall(node *ast.Node) *ast.Node {
	isCall := func(current *ast.Node) bool { return current.Kind == ast.KindCallExpression }
	for call := fixkit.Ancestor(node, isCall); call != nil; call = fixkit.Ancestor(tsx.Parent(call), isCall) {
		callee := call.Expression()
		if fixkit.Ancestor(node, func(current *ast.Node) bool { return current == callee }) != nil {
			return call
		}
	}
	return nil
}

type blockMembership struct {
	membership *membershipCallSite
	statement  *ast.Node
}

// sameBlockMemberships is every `source.includes(x)` whose lookup would go before a statement of block.
func sameBlockMemberships(sourceFile *ast.SourceFile, block *ast.Node, source string, rootName string) []blockMembership {
	var found []blockMembership
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if membership := membershipCall(current); membership != nil && nodeText(sourceFile, membership.receiver) == source {
			if where := outermostPlacement(sourceFile, membership.call, rootName, source); where != nil {
				statement := where.region
				if ast.IsStatement(statement) && tsx.Parent(statement) == block {
					found = append(found, blockMembership{membership: membership, statement: statement})
				}
			}
		}
		tsx.ForEachChild(current, visit)
	}
	visit(block)
	return found
}

func lastPropertyName(receiver *ast.Node) string {
	if receiver.Kind == ast.KindIdentifier {
		return receiver.Text()
	}
	return propertyName(receiver)
}

// chainSetBase names the Set of a chain such as `team.members` after the last property, unless another membership
// check in the file reads a different array with that name.
func chainSetBase(sourceFile *ast.SourceFile, receiver *ast.Node) string {
	source := nodeText(sourceFile, receiver)
	last := lastPropertyName(receiver)
	clash := false
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if clash {
			return
		}
		if other := membershipCall(current); other != nil && lastPropertyName(other.receiver) == last &&
			nodeText(sourceFile, other.receiver) != source {
			clash = true
		} else {
			tsx.ForEachChild(current, visit)
		}
	}
	visit(sourceFile.AsNode())
	if !clash {
		return last
	}
	parts := strings.Split(strings.Map(func(character rune) rune {
		if jskit.IsWhitespace(character) {
			return -1
		}
		return character
	}, source), ".")
	for index := 1; index < len(parts); index++ {
		parts[index] = capitalize(parts[index])
	}
	return strings.Join(parts, "")
}

// changedByOtherFunction reports a function outside the iteration that does more with the array than read it. The
// iteration may call it, so a Set built beforehand could miss what it adds.
func changedByOtherFunction(sourceFile *ast.SourceFile, region *ast.Node, name string) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if found {
			return
		}
		holdsRegion := current.Pos() <= region.Pos() && region.End() <= current.End()
		if ast.IsFunctionLike(current) && !holdsRegion && current.Body() != nil && !declaresNameWithin(current, name) {
			found = !onlyReadOnlyMembers(sourceFile, current.Body(), name, name)
			return
		}
		tsx.ForEachChild(current, visit)
	}
	visit(sourceFile.AsNode())
	return found
}

// changedByItsOwner reports an array read from an object the iteration calls, as in `const list = store.list` beside
// `store.add(item)`: the call can add to the same array.
func changedByItsOwner(sourceFile *ast.SourceFile, region *ast.Node, name string) bool {
	owners := map[string]bool{}
	tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsVariableDeclaration(node) || node.Initializer() == nil {
			return
		}
		initial := skipOuterExprsCopy(node.Initializer())
		readsMember := ast.IsPropertyAccessExpression(initial) || ast.IsElementAccessExpression(initial)
		if ast.IsIdentifier(node.Name()) && node.Name().Text() == name && readsMember ||
			ast.IsObjectBindingPattern(node.Name()) && mentionsName(node.Name(), name) {
			owners[ownerText(sourceFile, initial)] = true
		}
	})
	if len(owners) == 0 {
		return false
	}
	found := false
	tsx.ForEachDescendant(region, func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) {
			found = found || owners[ownerText(sourceFile, node.Expression())]
		}
	})
	return found
}

// ownerText is the name an access chain starts from: `store` for `store.lists[0].names`.
func ownerText(sourceFile *ast.SourceFile, chain *ast.Node) string {
	for ast.IsPropertyAccessExpression(chain) || ast.IsElementAccessExpression(chain) {
		chain = skipOuterExprsCopy(chain.Expression())
	}
	return nodeText(sourceFile, chain)
}

func membershipFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	flagged := calleeCall(input.Node)
	if flagged == nil {
		return nil
	}
	membership := membershipCall(flagged)
	if membership == nil || declaresNameWithin(sourceFile.AsNode(), "Set") {
		return nil
	}
	receiver, root := membership.receiver, membership.root
	rootName := root.Text()
	chained := receiver != root
	source := nodeText(sourceFile, receiver)
	taken := identifiersIn(sourceFile)
	base := rootName
	if chained {
		base = chainSetBase(sourceFile, receiver)
	}
	setName, ok := freshName(taken, base+"Set")
	if !ok {
		return nil
	}
	where := outermostPlacement(sourceFile, membership.call, rootName, source)
	if where == nil {
		return nil
	}
	if !chained && (changedByOtherFunction(sourceFile, where.region, rootName) || changedByItsOwner(sourceFile, where.region, rootName)) {
		return nil
	}
	calls := []*membershipCallSite{membership}
	covered := []*ast.Node{where.region}
	block := tsx.Parent(where.region)
	if ast.IsStatement(where.region) && block != nil && (ast.IsBlock(block) || block.Kind == ast.KindSourceFile) {
		group := sameBlockMemberships(sourceFile, block, source, rootName)
		if len(group) > 1 {
			statements := tsx.Statements(block)
			first := slices.Index(statements, group[0].statement)
			last := slices.Index(statements, group[len(group)-1].statement)
			covered = jsSlice(statements, first, last+1)
			if !allOnlyReadMembers(sourceFile, covered, rootName, source) {
				return nil
			}
			where = statementPlacement(sourceFile, group[0].statement, rootName)
			if where == nil {
				return nil
			}
			calls = calls[:0]
			for _, entry := range group {
				calls = append(calls, entry.membership)
			}
		}
	}
	built := source
	if chained && !onlyReadThroughChain(sourceFile, where.region, rootName, source) {
		rest := source[len(rootName):]
		if len(calls) > 1 || !plainChainRest.MatchString(rest) {
			return nil
		}
		if !onlyGuardedChainReads(sourceFile, where.region, rootName, source) {
			return nil
		}
		built = rootName + strings.ReplaceAll(rest, ".", "?.")
	}
	// A plain name that the iteration never changes can be read early; a property chain stays lazy.
	eager := !chained
	if eager {
		for _, region := range covered {
			if !onlyReadOnlyMembers(sourceFile, region, rootName, source) {
				eager = false
				break
			}
		}
	}
	construction := lookupConstruction{open: "new Set(", array: built, close: ")"}
	declarations, access, ok := lookupDeclarations(sourceFile, taken, declaredLookup{setName, where, construction, eager})
	if !ok {
		return nil
	}
	edits := where.edits(declarations...)
	for _, each := range calls {
		edits = append(edits, sitefix.Edit{Start: nodeStart(sourceFile, each.receiver), End: each.name.End(),
			NewText: access + ".has"})
	}
	note := "The Set is built on the first membership check. This assumes `" + source +
		"` stays unchanged between checks."
	if eager {
		note = "The Set is built once before the iteration. This assumes `" + source + "` stays unchanged while it runs."
	}
	return &sitefix.Result{Edits: edits, Note: note}
}

// jsSlice is array.slice(start, end) for indexes that may be -1 (counting from the end) or out of order.
func jsSlice(nodes []*ast.Node, start int, end int) []*ast.Node {
	normalize := func(index int) int {
		if index < 0 {
			return max(len(nodes)+index, 0)
		}
		return min(index, len(nodes))
	}
	start, end = normalize(start), normalize(end)
	if start >= end {
		return nil
	}
	return nodes[start:end]
}
