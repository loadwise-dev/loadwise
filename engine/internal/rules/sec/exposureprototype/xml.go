// Port of lib/security/exposure/xml.ts.
// xml-external-entities: libxmljs asked to load external entities or the DTD.
package exposureprototype

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// XmlNamespace is the `import * as` namespace of xml.ts (its `checks` export). The brief names it Namespace for every
// file of this package, so it is prefixed with the file stem. Registered in register.go.
var XmlNamespace model.SecurityCheckModule

const xmlRuleId = "xml-external-entities"
const xmlMessage = "This XML parser resolves external entities, which lets a document read local files or call internal URLs. Remove `noent`/`dtdload`."

var xmlParseFunctions = map[string]bool{"parseXml": true, "parseXmlString": true}
var xmlEntityOptions = []string{"noent", "dtdload"}
var xmlLibxmlModules = map[string]bool{"libxmljs": true, "libxmljs2": true}

func xmlCheck(call *ast.Node, context *model.SecurityRuleContext) {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return
	}
	callee := unwrap(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && !xmlParseFunctions[callee.Name().Text()] {
		return
	}
	info := context.LibraryCall(call)
	var functionName *string
	if info != nil {
		functionName = info.Method
		if functionName == nil {
			functionName = info.Exported
		}
	}
	if info == nil || info.Module == nil || *info.Module == "" || !xmlLibxmlModules[*info.Module] ||
		functionName == nil || *functionName == "" || !xmlParseFunctions[*functionName] {
		return
	}
	options := secexposure.ObjectLiteralOf(arguments[1], context.Checker)
	if options == nil {
		return
	}
	// One finding per call: the message already names both options.
	for _, name := range xmlEntityOptions {
		option := secexposure.LiteralsFindProperty(options, name)
		if option != nil && secexposure.IsTrue(option.Value) {
			context.Report(option.Property, xmlRuleId, xmlMessage, "", nil)
			return
		}
	}
}
