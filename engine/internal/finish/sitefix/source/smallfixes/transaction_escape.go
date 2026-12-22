package smallfixes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var identifierRe = jsre.MustCompile(`^[A-Za-z_$][\w$]*$`, "")

func declaresName(root *ast.Node, name string) bool {
	found := false
	var mentions func(*ast.Node) bool
	mentions = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node.Text() == name {
			return true
		}
		return tsx.ForEachChildUntil(node, mentions)
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		var binding *ast.Node
		if ast.IsVariableDeclaration(node) || ast.IsParameterDeclaration(node) ||
			ast.IsBindingElement(node) || ast.IsFunctionDeclaration(node) || ast.IsClassDeclaration(node) {
			binding = node.Name()
		}
		if binding != nil && mentions(binding) {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func runOnTransactionManager(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	receiverKind, _ := input.Finding.Get("transactionReceiver").(string)
	managerName, ok := input.Finding.Get("transactionManager").(string)
	if receiverKind == "" || !ok || !identifierRe.Test(managerName) {
		return nil
	}
	access := tsx.Parent(input.Node)
	if access == nil || !ast.IsPropertyAccessExpression(access) || access.Name() != input.Node {
		return nil
	}
	callback := fixkit.Ancestor(input.Node, func(current *ast.Node) bool {
		if !ast.IsFunctionLike(current) {
			return false
		}
		params := tsx.Parameters(current)
		return len(params) > 0 && ast.IsIdentifier(params[0].Name()) && params[0].Name().Text() == managerName
	})
	if callback == nil || callback.Body() == nil || declaresName(callback.Body(), managerName) {
		return nil
	}
	receiver := access.Expression()
	replacement := managerName
	note := "The manager variable replaces the shared one for this call."
	if receiverKind == "repository" {
		replacement = managerName + ".withRepository(" + fixkit.TextOf(source, receiver) + ")"
		note = "`withRepository` needs TypeORM 0.3.0 or newer."
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, receiver, replacement)},
		Note:  note,
	}
}

var typeormTxEscapeFix = fixkit.RequireReview(
	"The write now runs on the transaction connection and rolls back with it, instead of committing on its own. If it must persist when the transaction fails (an audit or failure record), move it after the transaction instead.",
	runOnTransactionManager,
	nil,
)
