// Port of lib/shared/analysis/function-summary-requests.ts.
package queryloopsguard

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Request fields that carry client input; req.user, req.session and ctx.state are server data.
var requestFields = map[string]bool{
	"body": true, "query": true, "params": true, "param": true, "headers": true, "header": true, "cookies": true,
	"signedCookies": true, "url": true, "originalUrl": true, "path": true, "hostname": true, "get": true, "input": true,
	"request": true, "req": true,
}

var requestParameterNames = map[string]bool{"req": true, "request": true, "ctx": true}

// requestReturnReader reads what a function returns from a request parameter, remembering each function it has judged.
type requestReturnReader struct {
	checker       *checker.Checker
	calleeOf      func(call *ast.Node) model.FunctionWithBody
	requestReturn map[model.FunctionWithBody]*model.RequestData
	judged        map[model.FunctionWithBody]bool
}

func createRequestReturnReader(typeChecker *checker.Checker, calleeOf func(call *ast.Node) model.FunctionWithBody) *requestReturnReader {
	return &requestReturnReader{
		checker:       typeChecker,
		calleeOf:      calleeOf,
		requestReturn: make(map[model.FunctionWithBody]*model.RequestData),
		judged:        make(map[model.FunctionWithBody]bool),
	}
}

func (reader *requestReturnReader) requestReturnOf(fn model.FunctionWithBody) *model.RequestData {
	if reader.judged[fn] {
		return reader.requestReturn[fn]
	}
	reader.judged[fn] = true
	reader.requestReturn[fn] = nil
	body := tsx.Unreparse(fn.Body())
	var returned []*ast.Node
	if ast.IsBlock(body) {
		for _, statement := range ReturnStatements(fn) {
			returned = append(returned, statement.Expression())
		}
	} else {
		returned = []*ast.Node{body}
	}
	var found *model.RequestData
search:
	for _, expression := range returned {
		if expression == nil {
			continue
		}
		for _, leaf := range valueLeaves(expression) {
			found = reader.requestValue(leaf, fn, 0)
			if found != nil {
				break search
			}
		}
	}
	reader.requestReturn[fn] = found
	return found
}

// { parameterIndex, path } when `node` reads client input from a request parameter of `fn`.
func (reader *requestReturnReader) requestValue(node *ast.Node, fn model.FunctionWithBody, aliasDepth int) *model.RequestData {
	value := securitybindings.StripExpression(tsx.Unreparse(node))
	if value == nil {
		return nil
	}
	if ast.IsCallExpression(value) {
		if forwarded := reader.forwardedRequestValue(value, fn); forwarded != nil {
			return forwarded
		}
	}
	fields := []string{}
	current := value
	for {
		if ast.IsCallExpression(current) {
			current = securitybindings.StripExpression(tsx.Unreparse(current.Expression()))
		} else if ast.IsPropertyAccessExpression(current) {
			fields = slices.Insert(fields, 0, current.Name().Text())
			current = securitybindings.StripExpression(tsx.Unreparse(current.Expression()))
		} else if ast.IsElementAccessExpression(current) {
			current = securitybindings.StripExpression(tsx.Unreparse(current.Expression()))
		} else {
			break
		}
	}
	if current == nil || !ast.IsIdentifier(current) {
		return nil
	}
	var declaration *ast.Node
	if symbol := reader.checker.GetSymbolAtLocation(current); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil && isConst(declaration) && aliasDepth == 0 && len(fields) == 0 {
		return reader.requestValue(declaration.Initializer(), fn, aliasDepth+1)
	}
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || tsx.Parent(declaration) != fn {
		return nil
	}
	parameterIndex := slices.Index(tsx.Parameters(fn), declaration)
	source, decided := taintpath.ParameterSource(declaration, reader.checker, "")
	if decided && source == nil {
		return nil
	}
	if source != nil && source.Taint != "" {
		return &model.RequestData{ParameterIndex: parameterIndex, Path: strings.Join(fields, ".")}
	}
	named := ast.IsIdentifier(declaration.Name()) && requestParameterNames[declaration.Name().Text()]
	// requestFields.has(fields[0]): an empty path reads `undefined`, which the set does not hold.
	if (source != nil || named) && len(fields) > 0 && requestFields[fields[0]] {
		return &model.RequestData{ParameterIndex: parameterIndex, Path: strings.Join(fields, ".")}
	}
	return nil
}

// `return readNext(req)` where readNext returns request data from the parameter given `req`.
func (reader *requestReturnReader) forwardedRequestValue(call *ast.Node, fn model.FunctionWithBody) *model.RequestData {
	callee := reader.calleeOf(call)
	var inner *model.RequestData
	if callee != nil {
		inner = reader.requestReturnOf(callee)
	}
	if inner == nil {
		return nil
	}
	arguments := tsx.Arguments(call)
	var argument *ast.Node
	if inner.ParameterIndex < len(arguments) {
		argument = securitybindings.StripExpression(arguments[inner.ParameterIndex])
	}
	if argument == nil || !ast.IsIdentifier(argument) {
		return nil
	}
	var declaration *ast.Node
	if symbol := reader.checker.GetSymbolAtLocation(argument); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil && ast.IsParameterDeclaration(declaration) && tsx.Parent(declaration) == fn {
		return &model.RequestData{ParameterIndex: slices.Index(tsx.Parameters(fn), declaration), Path: inner.Path}
	}
	return nil
}
