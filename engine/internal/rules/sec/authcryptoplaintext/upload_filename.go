// Port of lib/security/request-forgery/upload-filename.ts.
//
// upload-client-filename: multer disk storage that saves each upload under the file name the client
// sent.
package authcryptoplaintext

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestforgerycollection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// RuleId is ruleId of upload-filename.ts.
const RuleId = "upload-client-filename"

// UploadFilenameMessage is message of upload-filename.ts.
const UploadFilenameMessage = "Uploads are saved under the file name the client sent, so an upload with the same name replaces an earlier file and the client picks the extension it is served with. Generate the stored name (for example `randomUUID()` plus an allowlisted extension) and keep the original name as data."

// PreservingMethods: string methods that keep the name recognisable: `file.originalname.replace(/\s/g, '_')` still
// collides. A function because Go has no constant set.
func PreservingMethods() map[string]bool {
	return map[string]bool{"replace": true, "replaceAll": true, "toLowerCase": true, "trim": true, "normalize": true, "toString": true}
}

var preservingMethods = PreservingMethods()

const uploadFilenameMaxDepth = 4

func filenameCallback(options *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	literal := sharedmisc.SingleUseConstValue(options, context.Checker, nil)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, "filename", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return requestforgerycollection.NamedCallback(tsx.Unreparse(property.Initializer()), context.Checker)
	}
	return requestforgerycollection.NamedCallback(property, context.Checker)
}

// True when `expression` is the client's name itself, possibly re-cased, with characters replaced,
// reduced to its base name or followed by a constant suffix. depth is 0 for the first call.
func isClientName(expression *ast.Node, file *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	node := securitybindings.StripExpression(expression)
	if node == nil || depth > uploadFilenameMaxDepth {
		return false
	}
	next := func(child *ast.Node) bool { return isClientName(child, file, context, depth+1) }
	if ast.IsPropertyAccessExpression(node) {
		object := securitybindings.StripExpression(node.Expression())
		if node.Name().Text() != "originalname" || !ast.IsIdentifier(object) {
			return false
		}
		symbol := context.Checker.GetSymbolAtLocation(object)
		return symbol != nil && symbol.ValueDeclaration == file
	}
	if ast.IsIdentifier(node) {
		var declaration *ast.Node
		if symbol := context.Checker.GetSymbolAtLocation(node); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil && ast.IsBindingElement(declaration) && declaration.Parent == file.Name() {
			if !ast.IsObjectBindingPattern(file.Name()) || declaration.AsBindingElement().DotDotDotToken != nil {
				return false
			}
			bindingName := declaration.PropertyName()
			if bindingName == nil {
				bindingName = declaration.Name()
			}
			text, named := secmisc.NameText(bindingName)
			return named && text == "originalname"
		}
		return next(requestforgerycollection.AliasInitializer(node, context.Checker))
	}
	if ast.IsCallExpression(node) {
		if name := requestforgerycollection.BasenameArgument(node, context); name != nil {
			return next(name)
		}
		callee := tsx.Unreparse(node.Expression())
		return ast.IsPropertyAccessExpression(callee) && preservingMethods[callee.Name().Text()] && next(tsx.Unreparse(callee.Expression()))
	}
	named := requestforgerycollection.NameBeforeSuffix(node)
	return named != nil && next(named)
}

func CheckDiskStorage(call *ast.Node, context *model.SecurityRuleContext) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	callee := securitybindings.StripExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() != "diskStorage" {
		return
	}
	library := context.LibraryCall(call)
	if library == nil || library.Module == nil || *library.Module != "multer" {
		return
	}
	if name, ok := libraryMemberName(library); !ok || name != "diskStorage" {
		return
	}
	callback := filenameCallback(arguments[0], context)
	if callback == nil || ast.GetSourceFileOfNode(callback) != ast.GetSourceFileOfNode(call) {
		return
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) < 3 {
		return
	}
	file, done := parameters[1], parameters[2]
	body := callback.Body()
	if !ast.IsIdentifier(done.Name()) || body == nil {
		return
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			target := securitybindings.StripExpression(node.Expression())
			if symbol := context.Checker.GetSymbolAtLocation(target); symbol != nil && symbol.ValueDeclaration == done {
				callArguments := tsx.Arguments(node)
				if len(callArguments) > 1 && callArguments[1] != nil && isClientName(callArguments[1], file, context, 0) {
					context.Report(node, RuleId, UploadFilenameMessage, "", nil)
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
}
