package secexposure

import (
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const constantDepthLimit = 3

// FileMentions is fileMentions: a cheap per-file gate, most files never mention the library, so their calls need no
// resolution. The TS memoises the answer per source file; rules ask once per call node, so Go memoises each fragment
// per file too (the signature carries no context for a rule.Key).
func FileMentions(sourceFile *ast.SourceFile, fragments []string) bool {
	mentions := mentionsOf(sourceFile)
	return slices.ContainsFunc(fragments, mentions.contains)
}

// ContainsFold tells whether text has the fragment in any letter case. The fragment is lower-case ASCII.
func ContainsFold(text string, fragment string) bool {
	for start := 0; start+len(fragment) <= len(text); start++ {
		matched := 0
		for matched < len(fragment) && lowerASCII(text[start+matched]) == fragment[matched] {
			matched++
		}
		if matched == len(fragment) {
			return true
		}
	}
	return false
}

// fileMentions holds one file's answers. Programs share parsed files and run on different goroutines, and nearly every
// question repeats an earlier one, so a new answer replaces the map and a known one is read without a lock.
type fileMentions struct {
	text      string
	fragments atomic.Pointer[map[string]bool]
}

func newFileMentions(text string) *fileMentions {
	mentions := &fileMentions{text: text}
	mentions.fragments.Store(&map[string]bool{})
	return mentions
}

func (m *fileMentions) contains(fragment string) bool {
	if found, known := (*m.fragments.Load())[fragment]; known {
		return found
	}
	found := strings.Contains(m.text, fragment)
	for {
		answers := m.fragments.Load()
		extended := maps.Clone(*answers)
		extended[fragment] = found
		if m.fragments.CompareAndSwap(answers, &extended) {
			return found
		}
	}
}

// recentMentions finds the files being checked now without a weak key, whose creation takes a lock. The answers depend
// on the text alone, so a slot is matched by the text it holds, and it keeps at most that text alive.
var recentMentions [128]atomic.Pointer[fileMentions]

func recentSlot(text string) *atomic.Pointer[fileMentions] {
	const pageShift, cacheLineShift = 12, 6
	address := uintptr(unsafe.Pointer(unsafe.StringData(text)))
	return &recentMentions[(address>>pageShift^address>>cacheLineShift)%uintptr(len(recentMentions))]
}

func isSameText(first string, second string) bool {
	return len(first) == len(second) && unsafe.StringData(first) == unsafe.StringData(second)
}

// mentionsByFile is keyed weakly and each entry is deleted once its file is collected, so the table holds only the
// files still alive in the scan. A weak key never equals the key of a later file at the same address.
var mentionsByFile sync.Map // weak.Pointer[ast.SourceFile] -> *fileMentions

func mentionsOf(sourceFile *ast.SourceFile) *fileMentions {
	text := sourceFile.Text()
	slot := recentSlot(text)
	if recent := slot.Load(); recent != nil && isSameText(recent.text, text) {
		return recent
	}
	mentions := storedMentionsOf(sourceFile)
	slot.Store(mentions)
	return mentions
}

func storedMentionsOf(sourceFile *ast.SourceFile) *fileMentions {
	key := weak.Make(sourceFile)
	if known, ok := mentionsByFile.Load(key); ok {
		return known.(*fileMentions)
	}
	stored, loaded := mentionsByFile.LoadOrStore(key, newFileMentions(sourceFile.Text()))
	if !loaded {
		runtime.AddCleanup(sourceFile, func(key weak.Pointer[ast.SourceFile]) { mentionsByFile.Delete(key) }, key)
	}
	return stored.(*fileMentions)
}

// Keyed by file context: the typed and untyped passes over one tree must not share answers (the TS keys by checker).
var callInfoCache = rule.NewKey[map[*ast.Node]*model.LibraryCall]("secexposure.callInfo")

// LibraryInfo is libraryInfo: context.libraryCall resolves types, so each call is resolved once for every rule that
// asks; nil is TS undefined.
func LibraryInfo(call *ast.Node, context *model.SecurityRuleContext) *model.LibraryCall {
	calls := callInfoCache.InFile(context.Context, func() map[*ast.Node]*model.LibraryCall {
		return map[*ast.Node]*model.LibraryCall{}
	})
	info, known := calls[call]
	if !known {
		info = context.LibraryCall(call)
		calls[call] = info
	}
	return info
}

// LibraryFunction is libraryFunction: the name of the library function a call reaches (`verify` for `jwt.verify()`
// and for `verify()` imported from jsonwebtoken); ok is false when the call is not into one of modules.
func LibraryFunction(call *ast.Node, context *model.SecurityRuleContext, modules []string) (name string, ok bool) {
	info := LibraryInfo(call, context)
	if info == nil || info.Module == nil || *info.Module == "" || !slices.Contains(modules, *info.Module) {
		return "", false
	}
	functionName := info.Method
	if functionName == nil {
		functionName = info.Exported
	}
	if functionName == nil || *functionName == "default" {
		return "", false
	}
	return *functionName, true
}

// IsWebCryptoObject is isWebCryptoObject.
func IsWebCryptoObject(owner *ast.Node, checker *checker.Checker) bool {
	if ast.IsIdentifier(owner) {
		if coresyntaxast.IsUnshadowedGlobal(owner, "crypto", checker) {
			return true
		}
		binding := ModuleBinding(owner, checker)
		if binding == nil || binding.Module != "crypto" {
			return false
		}
		exported := ""
		if binding.Exported != nil {
			exported = *binding.Exported
		}
		return exported == "default" || exported == "*" || exported == "webcrypto"
	}
	if !(ast.IsPropertyAccessExpression(owner) || ast.IsElementAccessExpression(owner)) {
		return false
	}
	member, hasMember := coresyntaxast.StaticMemberName(owner)
	base := ast.SkipOuterExpressions(owner.Expression(), ast.OEKAll)
	if hasMember && member == "crypto" {
		return slices.ContainsFunc([]string{"globalThis", "window", "self"}, func(name string) bool {
			return coresyntaxast.IsUnshadowedGlobal(base, name, checker)
		})
	}
	if !hasMember || member != "webcrypto" || !ast.IsIdentifier(base) {
		return false
	}
	binding := ModuleBinding(base, checker)
	return binding != nil && binding.Module == "crypto" && binding.Exported != nil &&
		(*binding.Exported == "default" || *binding.Exported == "*")
}

// ModuleBinding is moduleBinding; nil is TS undefined.
func ModuleBinding(node *ast.Node, checker *checker.Checker) *model.ModuleBinding {
	if securitybindings.IsRequireCall(node) {
		if coresyntaxast.IsUnshadowedGlobal(node.Expression(), "require", checker) {
			exported := "*"
			return &model.ModuleBinding{Module: securitybindings.ModuleName(node.Arguments()[0].Text()), Exported: &exported}
		}
		return nil
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	var declaration *ast.Node
	if symbol := checker.GetSymbolAtLocation(node); symbol != nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	variable := declaration
	if declaration != nil && ast.IsBindingElement(declaration) {
		variable = declaration.Parent.Parent
	}
	if variable != nil && ast.IsVariableDeclaration(variable) && variable.Initializer() != nil {
		if variable.Parent.Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
		initializer := ast.SkipOuterExpressions(variable.Initializer(), ast.OEKAll)
		if !securitybindings.IsRequireCall(initializer) ||
			!coresyntaxast.IsUnshadowedGlobal(initializer.Expression(), "require", checker) {
			return nil
		}
	}
	return securitybindings.ImportedFrom(node, checker)
}

// ResolveConstant is resolveConstant: follows `const x = <expression>` chains in the same program to the expression
// that defines the value, also from the name of a shorthand `{ x }` property. depth is 0 for the first call (the TS
// default).
func ResolveConstant(expression *ast.Node, checker *checker.Checker, depth int) *ast.Node {
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsIdentifier(node) || depth > constantDepthLimit {
		return node
	}
	declaration := VariableDeclarationOf(node, checker)
	isConstant := declaration != nil && declaration.Parent.Flags&ast.NodeFlagsConst != 0
	if isConstant && declaration.Initializer() != nil {
		return ResolveConstant(declaration.Initializer(), checker, depth+1)
	}
	return node
}

// VariableDeclarationOf is variableDeclarationOf: the variable an identifier names, also from the name of a shorthand
// `{ x }` property; nil is TS undefined.
func VariableDeclarationOf(identifier *ast.Node, checker *checker.Checker) *ast.Node {
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(identifier.Parent) {
		symbol = checker.GetShorthandAssignmentValueSymbol(identifier.Parent)
	} else {
		symbol = checker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		return declaration
	}
	return nil
}

// A `const`, or a `let` that this file never assigns again, so its initializer is the value.
func isNeverReassigned(declaration *ast.Node, context *model.SecurityRuleContext) bool {
	if declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		return true
	}
	name := declaration.Name()
	if declaration.Parent.Flags&ast.NodeFlagsLet == 0 || !ast.IsIdentifier(name) {
		return false
	}
	return !slices.ContainsFunc(coresyntaxast.ReferencesOf(name, context.File.AsNode(), context.Checker), func(reference *ast.Node) bool {
		use := reference
		for ast.IsOuterExpression(use.Parent, ast.OEKAll) {
			use = use.Parent
		}
		return ast.IsAssignmentTarget(use)
	})
}

// ResolveStable is resolveStable: ResolveConstant that also follows `let` variables never reassigned. depth is 0 for
// the first call (the TS default).
func ResolveStable(expression *ast.Node, context *model.SecurityRuleContext, depth int) *ast.Node {
	node := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsIdentifier(node) || depth > constantDepthLimit {
		return node
	}
	declaration := VariableDeclarationOf(node, context.Checker)
	if declaration != nil && declaration.Initializer() != nil && isNeverReassigned(declaration, context) {
		return ResolveStable(declaration.Initializer(), context, depth+1)
	}
	return node
}

// PropertyKeyName is propertyKeyName; ok is false when the TS returns undefined.
func PropertyKeyName(nameNode *ast.Node) (name string, ok bool) {
	if nameNode == nil {
		return "", false
	}
	if ast.IsIdentifier(nameNode) || ast.IsStringLiteralLike(nameNode) {
		return nameNode.Text(), true
	}
	return "", false
}

// LastSegment is lastSegment: `secret` for `config.secret`, `config['secret']` and `secret`.
func LastSegment(node *ast.Node) (segment string, ok bool) {
	expression := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsIdentifier(expression) {
		return expression.Text(), true
	}
	if ast.IsPropertyAccessExpression(expression) {
		return expression.Name().Text(), true
	}
	if ast.IsElementAccessExpression(expression) && ast.IsStringLiteralLike(expression.AsElementAccessExpression().ArgumentExpression) {
		return expression.AsElementAccessExpression().ArgumentExpression.Text(), true
	}
	return "", false
}

// FindProperty returns the property assignment or shorthand property named name, nil when none.
func FindProperty(objectLiteral *ast.Node, name string) *ast.Node {
	for _, property := range objectLiteral.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			continue
		}
		if key, ok := PropertyKeyName(property.Name()); ok && key == name {
			return property
		}
	}
	return nil
}

// HasSpread is hasSpread.
func HasSpread(objectLiteral *ast.Node) bool {
	return slices.ContainsFunc(objectLiteral.Properties(), ast.IsSpreadAssignment)
}

// NameWords is nameWords, `name.split(/[^A-Za-z0-9]+|(?<=[a-z0-9])(?=[A-Z])|(?<=[A-Z])(?=[A-Z][a-z])/)` without the
// empty words, in lower case: `userPassword` -> ['user', 'password']; `JWT_SECRET` -> ['jwt', 'secret']; `OTPCode`
// -> ['otp', 'code']. A word is a run of ASCII letters and digits, cut before an upper-case letter that follows a
// lower-case letter or digit, and before the last capital of a capital run that a lower-case letter follows.
func NameWords(name string) []string {
	words := []string{}
	start := -1
	for index := 0; index <= len(name); index++ {
		if index == len(name) || !isASCIIAlphanumeric(name[index]) {
			if start >= 0 {
				words = append(words, lowerASCIIWord(name[start:index]))
				start = -1
			}
			continue
		}
		if start >= 0 && isASCIIUpper(name[index]) {
			previous := name[index-1]
			lowerNext := index+1 < len(name) && name[index+1] >= 'a' && name[index+1] <= 'z'
			if previous >= 'a' && previous <= 'z' || previous >= '0' && previous <= '9' || isASCIIUpper(previous) && lowerNext {
				words = append(words, lowerASCIIWord(name[start:index]))
				start = index
			}
		}
		if start < 0 {
			start = index
		}
	}
	return words
}

func isASCIIUpper(character byte) bool {
	return character >= 'A' && character <= 'Z'
}

func isASCIIAlphanumeric(character byte) bool {
	return isASCIIUpper(character) || character >= 'a' && character <= 'z' || character >= '0' && character <= '9'
}

func lowerASCII(letter byte) byte {
	if isASCIIUpper(letter) {
		return letter + ('a' - 'A')
	}
	return letter
}

func lowerASCIIWord(word string) string {
	for index := 0; index < len(word); index++ {
		if isASCIIUpper(word[index]) {
			return strings.ToLower(word)
		}
	}
	return word
}

// FunctionName is functionName: the name a function is declared or assigned under: `generateToken`,
// `const generateToken = () => ...`, a method; ok is false when the TS returns undefined.
func FunctionName(fn *ast.Node) (name string, ok bool) {
	if declaredName := fn.Name(); declaredName != nil && (ast.IsIdentifier(declaredName) || ast.IsStringLiteralLike(declaredName)) {
		return declaredName.Text(), true
	}
	parent := tsx.Parent(fn)
	if parent != nil && ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		return parent.Name().Text(), true
	}
	if parent != nil && (ast.IsPropertyAssignment(parent) || ast.IsPropertyDeclaration(parent)) {
		return PropertyKeyName(parent.Name())
	}
	return "", false
}

// IsFunctionExpressionLike is isFunctionExpressionLike.
func IsFunctionExpressionLike(node *ast.Node) bool {
	expression := ast.SkipOuterExpressions(node, ast.OEKAll)
	return ast.IsArrowFunction(expression) || ast.IsFunctionExpression(expression)
}

var shaDigestPrefix = jsre.MustCompile(`^sha-(?=\d+$)`, "")

// DigestName is digestName: Node's `createHash` accepts `sha-1` and `SHA-256` as aliases of `sha1` and `sha256`.
func DigestName(algorithm string) string {
	return shaDigestPrefix.Replace(jskit.ToLowerCase(algorithm), func(match *jsre.Match) string { return "sha" })
}
