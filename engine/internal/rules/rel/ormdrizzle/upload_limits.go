// Port of lib/performance/request/upload-limits.ts.

package ormdrizzle

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// uploadHelperKind tells the helper families apart where the TypeScript compares the `packages` arrays by identity.
type uploadHelperKind string

const (
	uploadHelperMulter      uploadHelperKind = "multer"
	uploadHelperBusboy      uploadHelperKind = "busboy"
	uploadHelperFileupload  uploadHelperKind = "express-fileupload"
	uploadHelperNestPackage uploadHelperKind = "nest"
)

// uploadHelperOf is the TS `UploadHelper`.
type uploadHelperOf struct {
	index    int
	packages []string
	kind     uploadHelperKind
}

// Position of the options argument for each upload helper.
var nestInterceptors = map[string]int{
	"FileInterceptor":       1,
	"FilesInterceptor":      2,
	"FileFieldsInterceptor": 1,
	"AnyFilesInterceptor":   0,
}
var nestPackages = []string{"@nestjs/platform-express"}
var multerPackages = []string{"multer", "@types/multer"}
var busboyPackages = []string{"busboy", "@types/busboy"}
var fileuploadPackages = []string{"express-fileupload", "@types/express-fileupload"}

// defaultExportHelpers lists the packages whose default export is the upload helper itself, in the TS Map's order.
var defaultExportHelpers = []struct {
	name     string
	packages []string
	kind     uploadHelperKind
}{
	{"multer", multerPackages, uploadHelperMulter},
	{"busboy", busboyPackages, uploadHelperBusboy},
	{"express-fileupload", fileuploadPackages, uploadHelperFileupload},
}
var uploadModules = []string{"multer", "busboy", "express-fileupload", "@nestjs/platform-express"}

// uploadFiles caches whether the file quotes an upload module.
var uploadFiles = rule.NewKey[bool]("R-rel-orm-drizzle.uploadFiles")

// uploadPackageCheck is `context.isPackageType` of the performance context (createPackageTypeChecker), once per file.
var uploadPackageCheck = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("R-rel-orm-drizzle.uploadPackageCheck")

// quotesUploadModule: resolving a binding asks the checker, and most files never load an upload package, so only files
// whose text quotes one (in an import or a require) are searched.
func quotesUploadModule(context *rule.Context) bool {
	return uploadFiles.InFile(context, func() bool {
		for _, name := range uploadModules {
			for _, quote := range []string{"'", "\"", "`"} {
				if strings.Contains(context.Text, quote+name+quote) {
					return true
				}
			}
		}
		return false
	})
}

// defaultExportHelper is `DEFAULT_EXPORT_HELPERS.get(name)`.
func defaultExportHelper(name string) (packages []string, kind uploadHelperKind, found bool) {
	for _, helper := range defaultExportHelpers {
		if helper.name == name {
			return helper.packages, helper.kind, true
		}
	}
	return nil, "", false
}

// boundName is the export an identifier is bound to, so `import { FileInterceptor as Upload }` and
// `const upload = require('multer')` count. The second result is false where TypeScript returns undefined.
func boundName(callee *ast.Node, context *rule.Context) (string, bool) {
	if !quotesUploadModule(context) {
		return "", false
	}
	binding := coresyntaxast.ResolveImportedBinding(callee, context.Checker, nil)
	if binding == nil || binding.Exported == nil {
		return "", false
	}
	if *binding.Exported != "default" && *binding.Exported != "*" {
		return *binding.Exported, true
	}
	if _, _, found := defaultExportHelper(binding.Module); found {
		return binding.Module, true
	}
	return "", false
}

// uploadHelper is nil where TypeScript returns undefined.
func uploadHelper(name string, hasName bool) *uploadHelperOf {
	if !hasName {
		return nil
	}
	if packages, kind, found := defaultExportHelper(name); found {
		return &uploadHelperOf{index: 0, packages: packages, kind: kind}
	}
	if index, found := nestInterceptors[name]; found {
		return &uploadHelperOf{index: index, packages: nestPackages, kind: uploadHelperNestPackage}
	}
	return nil
}

// calleeHelper: a binding that names no helper, such as a project re-export, falls back to the local name for the type
// check to confirm.
func calleeHelper(callee *ast.Node, context *rule.Context) *uploadHelperOf {
	if ast.IsIdentifier(callee) {
		bound, hasBound := boundName(callee, context)
		if helper := uploadHelper(bound, hasBound); helper != nil {
			return helper
		}
		return uploadHelper(callee.Text(), true)
	}
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return nil
	}
	name, hasName := coresyntaxast.StaticMemberName(callee)
	// Preserve the existing typed .multer member behavior. Nest option positions require a namespace.
	if ast.IsPropertyAccessExpression(callee) && hasName && name == "multer" {
		return uploadHelper(name, hasName)
	}
	owner := sharedmisc.UnwrapExpression(callee.Expression())
	if !ast.IsIdentifier(owner) || !quotesUploadModule(context) {
		return nil
	}
	binding := coresyntaxast.ResolveImportedBinding(owner, context.Checker, nil)
	if binding != nil && binding.Exported != nil && *binding.Exported == "*" && slices.Contains(nestPackages, binding.Module) {
		return uploadHelper(name, hasName)
	}
	return nil
}

// isUnsetValue: busboy applies fileSize only when it is a number, so `0` is a limit that truncates every file, while
// the other statically falsy values (`0n` included) leave uploads unlimited.
func isUnsetValue(value *ast.Node, typeChecker *checker.Checker) bool {
	if !coresyntaxast.StaticFalsy(value, typeChecker) {
		return false
	}
	expression := sharedmisc.UnwrapExpression(value)
	if ast.IsNumericLiteral(expression) {
		return false
	}
	if ast.IsPrefixUnaryExpression(expression) {
		prefix := expression.AsPrefixUnaryExpression()
		if (prefix.Operator == ast.KindPlusToken || prefix.Operator == ast.KindMinusToken) &&
			ast.IsNumericLiteral(sharedmisc.UnwrapExpression(prefix.Operand)) {
			return false
		}
	}
	return true
}

func usesReceiver(node *ast.Node) bool {
	if node.Kind == ast.KindThisKeyword || node.Kind == ast.KindSuperKeyword {
		return true
	}
	return tsx.ForEachChildUntil(node, usesReceiver)
}

// hasMutatingGetter: a getter can run while its object is spread and change which values subsequently get copied. One
// on the object itself can add or replace an option before it is read, through `this` or `super`.
func hasMutatingGetter(object *ast.Node) bool {
	pending := []*ast.Node{object}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		for _, property := range current.Properties() {
			if ast.IsGetAccessorDeclaration(property) && (current != object || usesReceiver(property)) {
				return true
			}
			if !ast.IsSpreadAssignment(property) {
				continue
			}
			spread := sharedmisc.UnwrapExpression(property.Expression())
			if ast.IsObjectLiteralExpression(spread) {
				pending = append(pending, spread)
			}
		}
	}
	return false
}

func hasUnknownPrototype(object *ast.Node) bool {
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			continue
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if ok && name == "__proto__" && sharedmisc.UnwrapExpression(property.Initializer()).Kind != ast.KindNullKeyword {
			return true
		}
	}
	return false
}

// uploadProperty: Multer reads these keys normally, so a missing own property may still have an inherited value. The
// second result is the TypeScript 'unknown'; a nil property with false is undefined.
func uploadProperty(object *ast.Node, key string) (property *ast.Node, unknown bool) {
	if hasMutatingGetter(object) {
		return nil, true
	}
	property, unknown = coresyntaxast.EffectiveProperty(object, key, nil, 0)
	if unknown {
		return nil, true
	}
	if property == nil && hasUnknownPrototype(object) {
		return nil, true
	}
	return property, false
}

// limitStatus is true for 'limited' (fileSize is set or cannot be judged statically) and false for 'missing'. The last
// write of each key decides; busboy reads any falsy `limits` as none.
func limitStatus(options *ast.Node, typeChecker *checker.Checker) (limited bool) {
	if options == nil {
		return false
	}
	literal := sharedmisc.UnwrapExpression(options)
	if !ast.IsObjectLiteralExpression(literal) {
		return true
	}
	limits, unknown := uploadProperty(literal, "limits")
	if limits == nil && !unknown {
		return false
	}
	if unknown || !ast.IsPropertyAssignment(limits) {
		return true
	}
	if coresyntaxast.StaticFalsy(limits.Initializer(), typeChecker) {
		return false
	}
	limitsLiteral := sharedmisc.UnwrapExpression(limits.Initializer())
	if !ast.IsObjectLiteralExpression(limitsLiteral) {
		return true
	}
	fileSize, unknown := uploadProperty(limitsLiteral, "fileSize")
	if fileSize == nil && !unknown {
		return false
	}
	if unknown || !ast.IsPropertyAssignment(fileSize) {
		return true
	}
	return !isUnsetValue(fileSize.Initializer(), typeChecker)
}

// UploadLimitsCheck is `check` of upload-limits.ts: MulterModule.register({ limits }) in another file also caps uploads;
// that is not visible from here.
func UploadLimitsCheck(node *ast.Node, context *rule.Context) {
	checkMultipartReader(node, context)
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
	helper := calleeHelper(callee, context)
	if helper == nil {
		return
	}
	isPackageType := uploadPackageCheck.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	if !isPackageType(callee, helper.packages, nil) {
		return
	}
	arguments := tsx.Arguments(node)
	for index := 0; index < len(arguments) && index < helper.index+1; index++ {
		if ast.IsSpreadElement(arguments[index]) {
			return
		}
	}
	if limitStatus(astkit.RawArgument(node, helper.index), context.Checker) {
		return
	}
	name := ""
	if ast.IsIdentifier(callee) {
		name = callee.Text()
	} else {
		name, _ = coresyntaxast.StaticMemberName(callee)
	}
	maxBytes := context.Scan.Policy.RuleOptions("upload-without-size-limit", perf.RelativeFile(context))["maxBytes"]
	var message string
	switch helper.kind {
	case uploadHelperBusboy:
		message = "`" + name + "` has no `limits.fileSize`, and busboy accepts files of any size by default. A large upload can fill memory or disk wherever the file stream goes. Choose a byte limit that supports the files this endpoint accepts."
	case uploadHelperFileupload:
		message = "`" + name + "` has no `limits.fileSize`, and express-fileupload accepts files of any size by default, holding each one in memory unless `useTempFiles` is set. Choose a byte limit that supports the files this endpoint accepts."
	default:
		message = "`" + name + "` has no local `limits.fileSize`. Large files can exhaust memory with memory storage. Check the application's effective upload limits, including any global Multer configuration, and choose a byte limit that supports the files this endpoint accepts."
	}
	details := rule.NewObject().Set("uploadOptionsIndex", helper.index)
	if isJSONNumber(maxBytes) {
		details.Set("uploadMaxBytes", maxBytes)
	}
	context.Report(callee, "upload-without-size-limit", message, "", details)
}

// isJSONNumber is `typeof value === 'number'` for a raw JSON value.
func isJSONNumber(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var number float64
	return (raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9')) && json.Unmarshal(raw, &number) == nil
}
