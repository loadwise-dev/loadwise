package writes

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of performance/site-fixes/delete-preflight.ts and preflightDigest from performance/orm/drizzle-write-preflight.ts.

var mockReturnMethodRe = jsre.MustCompile(`^mock(?:Resolved|Return)Value(?:Once)?$`, "")

func preflightDigest(source *ast.SourceFile, read *ast.Node, write *ast.Node) string {
	sum := sha256.Sum256([]byte(source.Text()[read.Pos():write.End()]))
	return hex.EncodeToString(sum[:])
}

func missingDeleteHeader(call *ast.Node) bool {
	if !ast.IsCallExpression(call) {
		return false
	}
	method := call.Expression()
	if ast.IsPropertyAccessExpression(method) {
		method = method.Name()
	}
	if !ast.IsIdentifier(method) || !mockReturnMethodRe.Test(method.Text()) {
		return false
	}
	args := call.Arguments()
	if len(args) == 0 {
		return true
	}
	value := args[0]
	if value.Kind == ast.KindNullKeyword || (ast.IsIdentifier(value) && value.Text() == "undefined") {
		return true
	}
	if ast.IsObjectLiteralExpression(value) {
		return true
	}
	if !ast.IsArrayLiteralExpression(value) {
		return false
	}
	elems := value.AsArrayLiteralExpression().Elements.Nodes
	if len(elems) == 0 {
		return true
	}
	header := elems[0]
	if !ast.IsObjectLiteralExpression(header) {
		return false
	}
	for _, prop := range header.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(prop) || ast.IsComputedPropertyName(prop.Name()) || prop.Name().Text() == "affectedRows" {
			return false
		}
	}
	return true
}

func hasVoidWhere(node *ast.Node) bool {
	if ast.IsPropertyAssignment(node) &&
		!ast.IsComputedPropertyName(node.Name()) &&
		node.Name().Text() == "where" &&
		missingDeleteHeader(node.Initializer()) {
		return true
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && hasVoidWhere(child) {
			found = true
		}
	})
	return found
}

func hasVoidDeleteMock(node *ast.Node) bool {
	if ast.IsPropertyAssignment(node) &&
		!ast.IsComputedPropertyName(node.Name()) &&
		node.Name().Text() == "delete" &&
		hasVoidWhere(node.Initializer()) {
		return true
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && hasVoidDeleteMock(child) {
			found = true
		}
	})
	return found
}

func incompatibleDeleteMock(absFileName string, load sitefix.Loader) bool {
	if load == nil {
		return false
	}
	dir := filepath.Dir(absFileName)
	ext := sitefix.Extname(absFileName)
	base := strings.TrimSuffix(filepath.Base(absFileName), ext)
	for _, suffix := range []string{"spec", "test"} {
		filename := base + "." + suffix + ext
		for _, candidateDir := range []string{dir, filepath.Join(dir, "__tests__")} {
			companion := load.Load(filepath.Join(candidateDir, filename))
			if companion != nil && companion.Source != nil && hasVoidDeleteMock(companion.Source.AsNode()) {
				return true
			}
		}
	}
	return false
}

func usesBinding(node *ast.Node, binding string) bool {
	if ast.IsIdentifier(node) && node.Text() == binding {
		return true
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && usesBinding(child, binding) {
			found = true
		}
	})
	return found
}

func deletePreflight(input sitefix.Input) *sitefix.Result {
	digest := input.Finding.Str("mysql2DeletePreflight")
	if digest == "" || input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	if incompatibleDeleteMock(input.File.Absolute, input.Load) {
		return nil
	}
	read := fixkit.EnclosingStatement(input.Node)
	if read == nil || !ast.IsVariableStatement(read) {
		return nil
	}
	list := read.AsVariableStatement().DeclarationList
	if list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	decls := list.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return nil
	}
	declaration := decls[0]
	if tsx.DeclaredType(declaration) != nil || !ast.IsArrayBindingPattern(declaration.Name()) {
		return nil
	}
	parent := tsx.Parent(read)
	if parent == nil || (!ast.IsBlock(parent) && !ast.IsSourceFile(parent)) {
		return nil
	}
	siblings := tsx.Statements(parent)
	position := slices.Index(siblings, read)
	if position < 0 || position+2 >= len(siblings) {
		return nil
	}
	guard := siblings[position+1]
	write := siblings[position+2]
	if !ast.IsIfStatement(guard) || preflightDigest(source, read, write) != digest {
		return nil
	}
	elements := declaration.Name().AsBindingPattern().Elements.Nodes
	if len(elements) == 0 {
		return nil
	}
	firstElement := elements[0]
	// A hole of an array pattern is a binding element without a name.
	if !ast.IsBindingElement(firstElement) || firstElement.Name() == nil || !ast.IsIdentifier(firstElement.Name()) {
		return nil
	}
	binding := firstElement.Name().Text()
	for _, earlier := range siblings[:position] {
		if usesBinding(earlier, binding) {
			return nil
		}
	}
	guardExpr := guard.AsIfStatement().Expression
	writeLineEnd := strings.IndexByte(text[write.End():], '\n')
	if writeLineEnd < 0 {
		writeLineEnd = len(text)
	} else {
		writeLineEnd += write.End()
	}
	if commentTokenRe.Test(text[read.Pos():guardExpr.End()]) ||
		commentTokenRe.Test(text[guard.End():writeLineEnd]) {
		return nil
	}
	resultName, ok := fixkit.FreshName(source, "deleteResult", nil)
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.ReplaceNode(source, read, "const ["+resultName+"] = "+fixkit.TextOf(source, write)),
			fixkit.ReplaceNode(source, guardExpr, resultName+".affectedRows === 0"),
			{Start: guard.End(), End: write.End(), NewText: ""},
		},
		RequiresReview: true,
		Note:           "The MySQL DELETE decides whether the row existed. A competing delete now triggers the existing missing-row error. Check concurrency expectations and ensure wrappers and tests return the mysql2 result tuple with affectedRows.",
	}
}
