package corejsonworking

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// What a binding refers to once assigned: another binding's value, or nil (undefined) when that is not known. A binding
// with no entry refers to itself. While a path is tried, Changes keeps what each binding it assigns referred to
// before, so undoing the path costs what it assigned rather than every alias known. Keys and values are symbols, the
// uncertain-referent marker or a withheld referent, so they are any.
type Aliases struct {
	Referents *jskit.Map[any, any]
	// Changes is nil when undefined.
	Changes *jskit.Map[any, any]
}

// For each symbol a name can refer to, the functions that assign it (nil member: undefined).
type WritersByName = *jskit.Map[string, *jskit.Map[any, *jskit.Set[*ast.Node]]]

// uncertainMarker has a field so that each value has its own address; the one instance is never written.
type uncertainMarker struct{ _ byte }

// A branch may leave the binding unchanged even when the joined value is no longer known.
var uncertainReferent = &uncertainMarker{}

// A binding known until a different function can write it.
type withheldReferent struct {
	value any
}

const (
	// 2 ** 32 - 1
	arrayIndexLimit = 4294967295
	// Bounds the walk up a class hierarchy; real element classes sit a few levels below `Array`.
	maxBaseDepth = 8
)

// Array methods that change the array they are called on.
var mutatingArrayMethods = map[string]bool{
	"push": true, "pop": true, "shift": true, "unshift": true, "splice": true,
	"sort": true, "reverse": true, "fill": true, "copyWithin": true,
}

// Map and Set methods that change the collection they are called on.
var mutatingCollectionMethods = map[string]bool{"set": true, "add": true, "delete": true, "clear": true}

var collectionTypeNames = map[string]bool{"Map": true, "Set": true, "WeakMap": true, "WeakSet": true}

// Array lookups that hand back one of the list's own elements, so changing the element changes the state value.
var elementLookupMethods = map[string]bool{"find": true, "findLast": true, "at": true}

// The default library interfaces that declare the array methods of arrays, tuples and typed arrays.
var indexedListOwner = jsre.MustCompile(`^(?:(?:Readonly)?Array|(?:Big)?(?:Int|Uint|Float)\d+(?:Clamped)?Array)$`, "")

// The default library interfaces that declare those methods.
var collectionOwner = jsre.MustCompile(`^(?:Weak)?(?:Map|Set)$`, "")

func referentOf(symbol any, aliases *Aliases) any {
	if referent, found := aliases.Referents.Get(symbol); found {
		return referent
	}
	return symbol
}

func MayReferToItself(symbol any, aliases *Aliases) bool {
	referent := referentOf(symbol, aliases)
	return referent == symbol || referent == any(uncertainReferent)
}

func assignReferent(aliases *Aliases, symbol any, referent any) {
	previous := referentOf(symbol, aliases)
	if previous == referent {
		return
	}
	if aliases.Changes != nil && !aliases.Changes.Has(symbol) {
		aliases.Changes.Set(symbol, previous)
	}
	aliases.Referents.Set(symbol, referent)
}

// Runs a path, undoes what it assigned and returns what each of those bindings referred to at its end.
func TryPath(aliases *Aliases, walkPath func()) *jskit.Map[any, any] {
	outerChanges := aliases.Changes
	changes := jskit.NewMap[any, any]()
	aliases.Changes = changes
	walkPath()
	aliases.Changes = outerChanges
	outcome := jskit.NewMap[any, any]()
	changes.Each(func(symbol any, previous any) {
		outcome.Set(symbol, referentOf(symbol, aliases))
		aliases.Referents.Set(symbol, previous)
	})
	return outcome
}

// Runs each path from the same starting aliases. An alias stays known afterwards only when every path agrees on it, so
// what one arm or a possibly skipped part assigns never reaches code that can run without it.
// keepWithheld defaults to false in TS.
func WalkAlternatives(aliases *Aliases, paths []func(), keepWithheld bool) {
	outcomes := make([]*jskit.Map[any, any], 0, len(paths))
	for _, walkPath := range paths {
		outcomes = append(outcomes, TryPath(aliases, walkPath))
	}
	symbols := jskit.NewSet[any]()
	for _, outcome := range outcomes {
		for _, symbol := range outcome.Keys() {
			symbols.Add(symbol)
		}
	}
	for _, symbol := range symbols.Values() {
		unchanged := referentOf(symbol, aliases)
		referents := make([]any, 0, len(outcomes))
		for _, outcome := range outcomes {
			if referent, found := outcome.Get(symbol); found {
				referents = append(referents, referent)
			} else {
				referents = append(referents, unchanged)
			}
		}
		agreed := referents[0]
		// Two paths can wrap the same value independently. It still needs the same proof at the read.
		allAgree := true
		for _, referent := range referents {
			if referent == agreed {
				continue
			}
			wrapped, isWrapped := referent.(*withheldReferent)
			agreedWrapped, isAgreedWrapped := agreed.(*withheldReferent)
			if !(isWrapped && isAgreedWrapped && wrapped.value == agreedWrapped.value) {
				allAgree = false
				break
			}
		}
		// A settling reaction can read its prefix again. An ordered read still has to prove it can use this value.
		var unavailable any = uncertainReferent
		if _, isWithheld := unchanged.(*withheldReferent); keepWithheld && isWithheld {
			unavailable = unchanged
		}
		if allAgree {
			assignReferent(aliases, symbol, agreed)
		} else {
			assignReferent(aliases, symbol, unavailable)
		}
	}
}

// `get rows() { return this.stored; }` beside a plain `stored` property gives the stored value, not a new one.
func returnsOwnData(getter *ast.Node) bool {
	holder := getter.Parent
	if getter.Body() == nil {
		return false
	}
	statements := tsx.Statements(getter.Body())
	if !ast.IsObjectLiteralExpression(holder) || len(statements) != 1 {
		return false
	}
	statement := statements[0]
	if !ast.IsReturnStatement(statement) || statement.Expression() == nil {
		return false
	}
	returned := unwrapped(tsx.Unreparse(statement.Expression()))
	if !coreresource.IsAccess(returned) || unwrapped(expressionOf(returned)).Kind != ast.KindThisKeyword {
		return false
	}
	field, found := coresyntaxast.StaticMemberName(returned)
	if !found {
		return false
	}
	property, _ := coresyntaxast.EffectiveProperty(holder, field, nil, 0)
	if property == nil {
		return false
	}
	return ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)
}

func isArrayIndexKey(name string) bool {
	index, ok := jskit.ToNumber(name)
	return ok &&
		!math.IsInf(index, 0) &&
		math.Trunc(index) == index &&
		index >= 0 &&
		index < arrayIndexLimit &&
		jskit.NumberToString(index) == name
}

// A getter may build a new value on every read, so what is read through one is not known to be part of state unless the
// getter only hands back a stored property. An unresolved computed read might also be a getter. The second result is
// false where TypeScript returns undefined.
func getterRead(access *ast.Node, typeChecker *checker.Checker) (isGetter bool, known bool) {
	var member *ast.Symbol
	if _, hasName := coresyntaxast.StaticMemberName(access); ast.IsElementAccessExpression(access) && !hasName {
		key := unwrapped(tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression))
		// Only the final operand supplies the key. The caller still evaluates all operands in order.
		for ast.IsBinaryExpression(key) && key.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken {
			key = unwrapped(tsx.Unreparse(key.AsBinaryExpression().Right))
		}
		initializer := key
		if ast.IsIdentifier(key) {
			initializer = sharedmisc.ConstInitializer(key, typeChecker)
		}
		if initializer == nil {
			return false, false
		}
		name, found := coresyntaxast.LiteralKey(initializer)
		if !found {
			return false, false
		}
		receiver := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(expressionOf(access)))
		member = typeChecker.GetPropertyOfType(receiver, name)
		// An indexed element need not have its own property symbol. Named accessors take priority over the index.
		if (member == nil || len(member.Declarations) == 0) && !(isArrayIndexKey(name) && typeChecker.IsArrayType(receiver)) {
			if !hasMatchingIndex(receiver, name, typeChecker) {
				return false, false
			}
		}
	} else {
		member = coreresource2.MemberSymbol(access, typeChecker)
	}
	if member != nil {
		for _, declaration := range member.Declarations {
			if ast.IsGetAccessorDeclaration(declaration) && !returnsOwnData(declaration) {
				return true, true
			}
		}
	}
	return false, true
}

// hasMatchingIndex reports whether an index signature of receiver covers the property name.
func hasMatchingIndex(receiver *checker.Type, name string, typeChecker *checker.Checker) bool {
	parsed, parsedOK := jskit.ToNumber(name)
	numeric := (parsedOK && jskit.NumberToString(parsed) == name) || (!parsedOK && name == "NaN")
	for _, info := range typeChecker.GetIndexInfosOfType(receiver) {
		flags := info.KeyType().Flags()
		if flags&checker.TypeFlagsString != 0 || (numeric && flags&checker.TypeFlagsNumber != 0) {
			return true
		}
	}
	return false
}

func readsGetter(access *ast.Node, typeChecker *checker.Checker) bool {
	isGetter, known := getterRead(access, typeChecker)
	return known && isGetter
}

// An alias is followed back to the state it points at, so `const alias = items; alias.push(x)` changes `items`.
func heldByRoot(expression *ast.Node, typeChecker *checker.Checker, aliases *Aliases) any {
	current := unwrapped(expression)
	for coreresource.IsAccess(current) {
		if isGetter, known := getterRead(current, typeChecker); !known || isGetter {
			return nil
		}
		current = unwrapped(expressionOf(current))
	}
	if !ast.IsIdentifier(current) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(current)
	if symbol == nil {
		return nil
	}
	referent := referentOf(symbol, aliases)
	if referent == any(uncertainReferent) {
		return nil
	}
	return referent
}

func StateSymbolOfRoot(expression *ast.Node, typeChecker *checker.Checker, aliases *Aliases) any {
	referent := heldByRoot(expression, typeChecker, aliases)
	if _, isWithheld := referent.(*withheldReferent); isWithheld {
		return nil
	}
	return referent
}

// A method with no declaration, as a local class's index signature leaves it, is only trusted on a type that the default
// library declares. A declared method is checked by its own declarations.
func isCollection(access *ast.Node, typeChecker *checker.Checker) bool {
	receiverType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(expressionOf(access)))
	symbol := receiverType.Symbol()
	if symbol == nil || !collectionTypeNames[symbol.Name] {
		return false
	}
	if member := coreresource2.MemberSymbol(access, typeChecker); member != nil && len(member.Declarations) > 0 {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

func unionMembers(valueType *checker.Type) []*checker.Type {
	if valueType.IsUnion() {
		if members := valueType.Types(); members != nil {
			return members
		}
	}
	return []*checker.Type{valueType}
}

// Arrays, tuples and typed arrays have numeric indexes, but so may a custom object, whose methods the caller checks
// separately. An unresolved or generic type is trusted, and so is `never`, which is what state initialized with only
// `null` or `undefined` narrows to.
func mayBeIndexedList(receiver *ast.Node, typeChecker *checker.Checker) bool {
	receiverType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(receiver))
	trustedFlags := checker.TypeFlagsAny | checker.TypeFlagsTypeParameter | checker.TypeFlagsNever
	for _, member := range unionMembers(receiverType) {
		if member.Flags()&trustedFlags != 0 || typeChecker.IsArrayType(member) {
			continue
		}
		hasNumberIndex := false
		for _, index := range typeChecker.GetIndexInfosOfType(member) {
			if index.KeyType().Flags()&checker.TypeFlagsNumber != 0 {
				hasNumberIndex = true
				break
			}
		}
		if !hasNumberIndex {
			return false
		}
	}
	return true
}

func isMutatingCall(callee *ast.Node, typeChecker *checker.Checker) bool {
	if !coreresource.IsAccess(callee) {
		return false
	}
	method, found := coresyntaxast.StaticMemberName(callee)
	if !found {
		return false
	}
	if mutatingArrayMethods[method] {
		return mayBeIndexedList(expressionOf(callee), typeChecker) &&
			coreresource2.IsBuiltInMember(callee, indexedListOwner, typeChecker, false)
	}
	if !mutatingCollectionMethods[method] {
		return false
	}
	// The type rules out untyped receivers and local look-alikes, and the declaration a method of another owner.
	return isCollection(callee, typeChecker) && coreresource2.IsBuiltInMember(callee, collectionOwner, typeChecker, false)
}

func withheldValueAt(name *ast.Node, referent *withheldReferent, typeChecker *checker.Checker) any {
	if isReboundBeforeReaction(name, name, typeChecker) {
		return nil
	}
	if isReboundOnlyFurtherAlong(name, typeChecker) {
		return referent.value
	}
	return nil
}

// The state a mutation of `receiver` changes. A promise reaction reads an alias when it runs, which may be after
// something else has given the alias another value.
func mutatedStateOf(receiver *ast.Node, typeChecker *checker.Checker, aliases *Aliases) any {
	referent := heldByRoot(receiver, typeChecker, aliases)
	root := unwrapped(receiver)
	for coreresource.IsAccess(root) {
		root = unwrapped(expressionOf(root))
	}
	if referent == nil || !ast.IsIdentifier(root) {
		return referent
	}
	if symbol := typeChecker.GetSymbolAtLocation(root); symbol != nil && referent == any(symbol) {
		return referent
	}
	if withheld, isWithheld := referent.(*withheldReferent); isWithheld {
		return withheldValueAt(root, withheld, typeChecker)
	}
	if isReboundBeforeReaction(root, root, typeChecker) {
		return nil
	}
	return referent
}

func MutatedSymbolOf(node *ast.Node, typeChecker *checker.Checker, aliases *Aliases) any {
	if ast.IsCallExpression(node) {
		callee := unwrapped(expressionOf(node))
		// A call result in the chain (`items.map(...).sort()`) is a copy, and the root lookup finds no state behind it.
		if isMutatingCall(callee, typeChecker) {
			return mutatedStateOf(expressionOf(callee), typeChecker, aliases)
		}
		return nil
	}
	if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		target := unwrapped(tsx.Unreparse(node.AsBinaryExpression().Left))
		// A logical assignment is skipped only when the value that state holds is known; a declared or asserted type does
		// not show it.
		if !coreresource.IsAccess(target) || isSkippedByInitialValue(node.AsBinaryExpression().OperatorToken.Kind, target, typeChecker) {
			return nil
		}
		return mutatedStateOf(expressionOf(target), typeChecker, aliases)
	}
	if ast.IsPrefixUnaryExpression(node) || ast.IsPostfixUnaryExpression(node) {
		var operator ast.Kind
		var operand *ast.Node
		if ast.IsPrefixUnaryExpression(node) {
			operator, operand = node.AsPrefixUnaryExpression().Operator, node.AsPrefixUnaryExpression().Operand
		} else {
			operator, operand = node.AsPostfixUnaryExpression().Operator, node.AsPostfixUnaryExpression().Operand
		}
		isStep := operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
		target := unwrapped(tsx.Unreparse(operand))
		if isStep && coreresource.IsAccess(target) {
			return mutatedStateOf(expressionOf(target), typeChecker, aliases)
		}
	}
	return nil
}

// Every name written in `target`, including destructured ones, no longer has a known value.
func ForgetWritten(target *ast.Node, typeChecker *checker.Checker, aliases *Aliases) {
	relmisc.WalkNodes(target, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || !ast.IsAssignmentTarget(node) {
			return false
		}
		if symbol := writtenSymbol(node, typeChecker); symbol != nil {
			assignReferent(aliases, symbol, nil)
		}
		return false
	}, nil)
}

// Writes other than `name = value`, such as `[alias] = [[]]`, `alias &&= copy` or `for (alias of lists)`.
func ForgetOverwritten(node *ast.Node, typeChecker *checker.Checker, aliases *Aliases) {
	parent := tsx.Parent(node)
	// A loop assigns its target before the body runs, so it is forgotten as soon as the target is reached.
	if ast.IsForInOrOfStatement(parent) && parent.AsForInOrOfStatement().Initializer == node {
		ForgetWritten(node, typeChecker, aliases)
	}
	if ast.IsPrefixUnaryExpression(node) {
		ForgetWritten(tsx.Unreparse(node.AsPrefixUnaryExpression().Operand), typeChecker, aliases)
	} else if ast.IsPostfixUnaryExpression(node) {
		ForgetWritten(tsx.Unreparse(node.AsPostfixUnaryExpression().Operand), typeChecker, aliases)
	} else if ast.IsBinaryExpression(node) && coreresource.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		left := tsx.Unreparse(node.AsBinaryExpression().Left)
		isPlainName := node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken && ast.IsIdentifier(left)
		if !isPlainName {
			ForgetWritten(left, typeChecker, aliases)
		}
	}
}

// For each symbol a name can refer to, the functions that assign it. Resolved once per name, so many aliases that share
// a name do not resolve the same writes again.
func writersOf(name *ast.Node, typeChecker *checker.Checker, writersByName WritersByName) *jskit.Map[any, *jskit.Set[*ast.Node]] {
	if cached, found := writersByName.Get(name.Text()); found {
		return cached
	}
	writers := jskit.NewMap[any, *jskit.Set[*ast.Node]]()
	for _, target := range assignedIdentifiers(ast.GetSourceFileOfNode(name), typeChecker).named(name.Text()) {
		symbol := writtenSymbol(target, typeChecker)
		if symbol == nil {
			continue
		}
		owner := tsx.FindAncestor(target, ast.IsFunctionLike)
		if owners, found := writers.Get(symbol); found {
			owners.Add(owner)
		} else {
			writers.Set(symbol, jskit.NewSet(owner))
		}
	}
	writersByName.Set(name.Text(), writers)
	return writers
}

// Another function may run at any point, so a binding it assigns has no value that source order can show.
func isWrittenByAnotherFunction(name *ast.Node, typeChecker *checker.Checker, writersByName WritersByName) bool {
	symbol := typeChecker.GetSymbolAtLocation(name)
	declaration := firstDeclaration(symbol)
	if symbol == nil || declaration == nil {
		return false
	}
	declaringFunction := tsx.FindAncestor(declaration, ast.IsFunctionLike)
	owners, found := writersOf(name, typeChecker, writersByName).Get(symbol)
	return found && (owners.Len() > 1 || !owners.Has(declaringFunction))
}

// Only a getter named by an array index, or by a computed key that may be one, can answer a numeric element read. A
// symbol key, such as `[Symbol.iterator]` or a declared `unique symbol`, never is.
func mayAnswerNumericRead(name *ast.Node, typeChecker *checker.Checker) bool {
	key := name
	if ast.IsComputedPropertyName(name) {
		key = unwrapped(tsx.Unreparse(name.Expression()))
	}
	if ast.IsNumericLiteral(key) || ast.IsStringLiteral(key) {
		return isArrayIndexKey(key.Text())
	}
	if !ast.IsComputedPropertyName(name) {
		return false
	}
	return typeChecker.GetTypeAtLocation(key).Flags()&checker.TypeFlagsESSymbolLike == 0
}

// A static accessor belongs to the class, not to the instances whose elements are read.
func isInstanceGetter(member *ast.Node) bool {
	return ast.IsGetAccessorDeclaration(member) && !ast.HasStaticModifier(member)
}

func declaresCopyingGetter(declaration *ast.Node, numericOnly bool, typeChecker *checker.Checker) bool {
	var members []*ast.Node
	if ast.IsClassLike(declaration) || ast.IsInterfaceDeclaration(declaration) || ast.IsTypeLiteralNode(declaration) {
		members = declaration.Members()
	} else if ast.IsObjectLiteralExpression(declaration) {
		members = declaration.Properties()
	}
	for _, member := range members {
		if isInstanceGetter(member) &&
			!returnsOwnData(member) &&
			(!numericOnly || mayAnswerNumericRead(member.Name(), typeChecker)) {
			return true
		}
	}
	return false
}

type pendingType struct {
	valueType *checker.Type
	depth     int
}

// A getter such as `get 0()` may build a fresh value on every read. Element lookups by built-in methods read through
// it too, and so may an index the analysis cannot resolve. The receiver's type, the members of a union or
// intersection, and their base classes are searched, for getters a numeric key can reach when `numericOnly` is set.
func declaresGetter(receiver *ast.Node, typeChecker *checker.Checker, numericOnly bool) bool {
	receiverType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(receiver))
	// Only a union or intersection has members; the native engine's `types` throws on any other type.
	members := []*checker.Type{receiverType}
	if receiverType.Flags()&(checker.TypeFlagsUnion|checker.TypeFlagsIntersection) != 0 && receiverType.Types() != nil {
		members = receiverType.Types()
	}
	pending := make([]pendingType, 0, len(members))
	for _, member := range members {
		pending = append(pending, pendingType{valueType: member})
	}
	visited := map[*checker.Type]bool{}
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if visited[next.valueType] {
			continue
		}
		visited[next.valueType] = true
		var declarations []*ast.Node
		if symbol := next.valueType.Symbol(); symbol != nil {
			declarations = symbol.Declarations
		}
		isClassOrInterface := false
		for _, declaration := range declarations {
			if declaresCopyingGetter(declaration, numericOnly, typeChecker) {
				return true
			}
		}
		for _, declaration := range declarations {
			if ast.IsClassLike(declaration) || ast.IsInterfaceDeclaration(declaration) {
				isClassOrInterface = true
				break
			}
		}
		if !isClassOrInterface || next.depth+1 >= maxBaseDepth {
			continue
		}
		for _, base := range typeChecker.GetBaseTypes(next.valueType) {
			pending = append(pending, pendingType{valueType: base, depth: next.depth + 1})
		}
	}
	return false
}

func isNumericKey(key *ast.Node, typeChecker *checker.Checker) bool {
	keyType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(key))
	for _, member := range unionMembers(keyType) {
		if member.Flags()&checker.TypeFlagsNumberLike == 0 {
			return false
		}
	}
	return true
}

// `items[i]` reads an element unless a getter may answer it.
func readsElement(access *ast.Node, typeChecker *checker.Checker) bool {
	if isGetter, known := getterRead(access, typeChecker); known {
		return !isGetter
	}
	numericOnly := ast.IsElementAccessExpression(access) &&
		isNumericKey(tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression), typeChecker)
	return !declaresGetter(expressionOf(access), typeChecker, numericOnly)
}

// The list `items` in `items.find(...)`, `items.at(i)` or `items[i]`: the element shares the list's state value.
// A getter such as `get 0()` may build a fresh value, so a read through one is not an element.
func elementLookupReceiver(value *ast.Node, typeChecker *checker.Checker) *ast.Node {
	var receiver *ast.Node
	if ast.IsElementAccessExpression(value) &&
		mayBeIndexedList(expressionOf(value), typeChecker) &&
		readsElement(value, typeChecker) {
		receiver = expressionOf(value)
	} else if ast.IsCallExpression(value) {
		callee := unwrapped(expressionOf(value))
		if coreresource.IsAccess(callee) {
			method, found := coresyntaxast.StaticMemberName(callee)
			if found &&
				elementLookupMethods[method] &&
				mayBeIndexedList(expressionOf(callee), typeChecker) &&
				coreresource2.IsBuiltInMember(callee, indexedListOwner, typeChecker, false) &&
				!declaresGetter(expressionOf(callee), typeChecker, true) {
				receiver = expressionOf(callee)
			}
		}
	}
	if receiver == nil {
		return nil
	}
	root := unwrapped(receiver)
	if ast.IsIdentifier(root) {
		return root
	}
	return nil
}

// `const alias = items` makes `alias` another name for the same state value, until it is assigned something else.
// Only a plain name, or an element looked up in it (`items.find(...)`, `items[i]`), shares the value. The state
// binding itself stops referring to the state value when it is assigned a replacement.
func RecordAlias(node *ast.Node, typeChecker *checker.Checker, aliases *Aliases, writersByName WritersByName) {
	var name, value *ast.Node
	if ast.IsVariableDeclaration(node) && node.Initializer() != nil {
		name = node.Name()
		value = tsx.Unreparse(node.Initializer())
	} else if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		name = tsx.Unreparse(node.AsBinaryExpression().Left)
		value = tsx.Unreparse(node.AsBinaryExpression().Right)
	} else {
		return
	}
	if !ast.IsIdentifier(name) {
		return
	}
	aliasSymbol := typeChecker.GetSymbolAtLocation(name)
	if aliasSymbol == nil {
		return
	}
	named := unwrapped(value)
	copied := named
	if !ast.IsIdentifier(named) {
		copied = elementLookupReceiver(named, typeChecker)
	}
	var held any
	if copied != nil {
		if namedSymbol := typeChecker.GetSymbolAtLocation(copied); namedSymbol != nil {
			held = referentOf(namedSymbol, aliases)
		}
	}
	shared := held
	if withheld, isWithheld := held.(*withheldReferent); isWithheld {
		shared = withheldValueAt(copied, withheld, typeChecker)
	}
	// `rows = rows[0]` gives the state binding one of its elements: a value inside the state, not the state itself.
	referent := shared
	if copied != named && shared == any(aliasSymbol) {
		referent = nil
	}
	// Giving a binding its own value back is not an alias, so writes elsewhere do not matter to it.
	isWithheld := referent != nil &&
		referent != any(uncertainReferent) &&
		referent != any(aliasSymbol) &&
		isWrittenByAnotherFunction(name, typeChecker, writersByName)
	if isWithheld {
		assignReferent(aliases, aliasSymbol, &withheldReferent{value: referent})
	} else {
		assignReferent(aliases, aliasSymbol, referent)
	}
}
