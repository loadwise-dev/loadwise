package depsexposure

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A check reads a SecurityRuleContext. The analyzer's own is used when linked (registry/link_O_sec_exposure.go);
// otherwise the members this package reads are rebuilt here, once per file.

var securityContexts = rule.NewKey[*model.SecurityRuleContext]("depsexposure.securityContext")
var programTaints = rule.NewKey[model.TaintApi]("depsexposure.taint")

// lazyTaint is `get taint()` of the security rule context: createTaint(program) on first use.
type lazyTaint struct {
	context *rule.Context
}

func (lazy lazyTaint) api() model.TaintApi {
	return programTaints.InProgram(lazy.context.Program, func() model.TaintApi {
		return *taintcall.CreateTaint(lazy.context.Program.TS)
	})
}

func (lazy lazyTaint) Trace(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
	return lazy.api().Trace(expression, sinkKind, parameterModel)
}

func (lazy lazyTaint) IsUntracedParameter(expression *ast.Node) bool {
	return lazy.api().IsUntracedParameter(expression)
}

func (lazy lazyTaint) UrlControl(expression *ast.Node) *model.UrlControl {
	return lazy.api().UrlControl(expression)
}

// securityContextOf is the SecurityRuleContext of the file `context` runs on.
func securityContextOf(context *rule.Context) *model.SecurityRuleContext {
	if shared, linked := sec.SecurityContext(context); linked {
		return shared
	}
	return securityContexts.InFile(context, func() *model.SecurityRuleContext {
		libraryCalls := map[*ast.Node]*model.LibraryCall{}
		return &model.SecurityRuleContext{
			Context: context,
			Taint:   lazyTaint{context: context},
			LibraryCall: func(call *ast.Node) *model.LibraryCall {
				found, known := libraryCalls[call]
				if !known {
					found = securitybindings.LibraryCall(call, context)
					libraryCalls[call] = found
				}
				return found
			},
		}
	})
}
