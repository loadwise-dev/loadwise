// Port of lib/security/exposure/js-yaml.ts.
package authcryptoplaintext

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/injection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taint"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const jsYamlRuleId = "js-yaml-unsafe-schema"

var jsYamlLoaders = map[string]bool{"load": true, "loadAll": true, "safeLoad": true, "safeLoadAll": true}

// installedMajorCache is `versions` of the TypeScript, a WeakMap keyed by the rule context: one analysed file.
type installedMajorCache struct {
	computed bool
	// major is 0 when the TypeScript's value is undefined (no resolved js-yaml).
	major int
}

var installedMajors = rule.NewKey[*installedMajorCache]("authcryptoplaintext.jsYamlVersions")

const schemaApiMajor = 4

// optionAliasIndexes is the WeakMap of the same name: declaration -> the nodes that bind it to another name.
var optionAliasIndexes = rule.NewKey[map[*ast.Node][]*ast.Node]("authcryptoplaintext.jsYamlOptionAliases")

const maxSafeInteger = 9007199254740991

// semver's FULL pattern: `v`, MAINVERSION, an optional prerelease and optional build metadata.
var semverVersion = jsre.MustCompile(
	`^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][a-zA-Z0-9-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][a-zA-Z0-9-]*))*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`,
	"")

// semverMajor is `valid(version)` followed by `major(version)`: ok is false when semver does not accept the version.
func semverMajor(version string) (major int, ok bool) {
	const maxVersionLength = 256
	if len(version) > maxVersionLength {
		return 0, false
	}
	match := semverVersion.Exec(jskit.Trim(version))
	if match == nil {
		return 0, false
	}
	var parts [3]float64
	for index := range parts {
		text, _ := match.Group(index + 1)
		number, _ := jskit.ToNumber(text)
		if number > maxSafeInteger {
			return 0, false
		}
		parts[index] = number
	}
	return int(parts[0]), true
}

// resolvedMajor: ok is false where the TypeScript returns undefined.
func resolvedMajor(context *model.SecurityRuleContext) (major int, ok bool) {
	program := context.Program.TS
	// Reuse the compiler cache. Dependency ranges, @types packages and unavailable resolution do not
	// establish the installed loader version. Without it, judge the call as js-yaml 4: then only an
	// explicit `DEFAULT_SCHEMA.extend(jsTypes.all)` schema reports, an API that exists only in 4.
	for _, specifier := range context.File.Imports() {
		if specifier.Text() != "js-yaml" {
			continue
		}
		mode := program.GetModeForUsageLocation(context.File, specifier)
		resolved := program.GetResolvedModule(context.File, specifier.Text(), mode)
		var packageName, packageVersion string
		if resolved != nil {
			packageName, packageVersion = resolved.PackageId.Name, resolved.PackageId.Version
		}
		if packageName != "js-yaml" {
			return schemaApiMajor, true
		}
		resolvedVersion, valid := semverMajor(packageVersion)
		if !valid {
			return schemaApiMajor, true
		}
		if ok && major != resolvedVersion {
			return schemaApiMajor, true
		}
		major, ok = resolvedVersion, true
	}
	return major, ok
}

// installedMajor: ok is false where the TypeScript returns undefined.
func installedMajor(context *model.SecurityRuleContext) (major int, ok bool) {
	cache := installedMajors.InFile(context.Context, func() *installedMajorCache { return &installedMajorCache{} })
	if !cache.computed {
		cache.computed = true
		enabled := context.Scan.Policy.IsRuleEnabled(jsYamlRuleId, context.File.FileName())
		if enabled {
			if resolved, known := resolvedMajor(context); known {
				cache.major = resolved
			}
		}
	}
	return cache.major, cache.major != 0
}

// importedMember: the export of `module` the expression names; ok is false where the TypeScript returns undefined.
// expression may be nil.
func importedMember(expression *ast.Node, module string, context *model.SecurityRuleContext) (member string, ok bool) {
	value := securitybindings.StripExpression(expression)
	if value == nil || referenceWasWritten(value, context) {
		return "", false
	}
	if ast.IsIdentifier(value) {
		binding := securitybindings.ImportedFrom(value, context.Checker)
		if binding != nil && binding.Module == module && binding.Exported != nil {
			return *binding.Exported, true
		}
		return "", false
	}
	if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		binding := securitybindings.ImportedFrom(securitybindings.StripExpression(value.Expression()), context.Checker)
		if binding != nil && binding.Module == module {
			return coresyntaxast.StaticMemberName(value)
		}
	}
	return "", false
}

func enablesConstructors(schema *ast.Node, version int, context *model.SecurityRuleContext) bool {
	original := securitybindings.StripExpression(schema)
	value := original
	if ast.IsIdentifier(original) {
		if initializer := injection.InitializerOf(original, context.Checker); initializer != nil {
			value = initializer
		}
	}
	if version == 3 {
		member, ok := importedMember(value, "js-yaml", context)
		return ok && member == "DEFAULT_FULL_SCHEMA"
	}
	if version != 4 || !ast.IsCallExpression(value) {
		return false
	}
	callee := securitybindings.StripExpression(value.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "extend" {
		return false
	}
	base, _ := importedMember(callee.Expression(), "js-yaml", context)
	if !slices.Contains([]string{"DEFAULT_SCHEMA", "JSON_SCHEMA", "CORE_SCHEMA", "FAILSAFE_SCHEMA"}, base) {
		return false
	}
	arguments := tsx.Arguments(value)
	if len(arguments) == 0 {
		return false
	}
	types, _ := importedMember(arguments[0], "js-yaml-js-types", context)
	return slices.Contains([]string{"all", "function"}, types)
}

// argumentAt is `args[index]`; nil past the end.
func argumentAt(args []*ast.Node, index int) *ast.Node {
	if index < len(args) {
		return args[index]
	}
	return nil
}

// optionsArgument returns nil where the TypeScript returns undefined.
func optionsArgument(args []*ast.Node, name string, context *model.SecurityRuleContext) *ast.Node {
	second := securitybindings.StripExpression(argumentAt(args, 1))
	if !strings.HasSuffix(name, "All") {
		return second
	}
	if third := argumentAt(args, 2); third != nil {
		return securitybindings.StripExpression(third)
	}
	if secexposure.ObjectLiteralOf(second, context.Checker) != nil {
		return second
	}
	return nil
}

func hasUnknownPrototype(options *ast.Node) bool {
	return slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		name, named := coresyntaxast.StaticPropertyName(property.Name(), nil)
		return named && name == "__proto__" &&
			securitybindings.StripExpression(property.Initializer()).Kind != ast.KindNullKeyword
	})
}

func bindingOf(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	return firstDeclaration(typeChecker.GetSymbolAtLocation(identifier))
}

func mayPrecede(other *ast.Node, use *ast.Node) bool {
	if other.End() <= use.Pos() || tsx.FindAncestor(other, ast.IsFunctionLike) != tsx.FindAncestor(use, ast.IsFunctionLike) {
		return true
	}
	// A write later in the loop can reach the use on a subsequent iteration.
	for parent := tsx.Parent(use); parent != nil && !ast.IsFunctionLike(parent); parent = tsx.Parent(parent) {
		if ast.IsIterationStatement(parent, false) && parent.Pos() <= other.Pos() && other.End() <= parent.End() {
			return true
		}
	}
	return false
}

func bindingWasAssigned(declaration *ast.Node, use *ast.Node, context *model.SecurityRuleContext) bool {
	return slices.ContainsFunc(taint.AssignmentsTo(declaration, context.File.AsNode(), context.Checker), func(assignment *ast.Node) bool {
		return mayPrecede(assignment, use)
	})
}

func referenceWasWritten(reference *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsIdentifier(reference) {
		declaration := bindingOf(reference, context.Checker)
		return declaration != nil && bindingWasAssigned(declaration, reference, context)
	}
	if !ast.IsPropertyAccessExpression(reference) && !ast.IsElementAccessExpression(reference) {
		return false
	}
	receiver := securitybindings.StripExpression(reference.Expression())
	if !ast.IsIdentifier(receiver) {
		return false
	}
	declaration := bindingOf(receiver, context.Checker)
	if declaration == nil {
		return false
	}
	member, hasMember := coresyntaxast.StaticMemberName(reference)
	return bindingWasAssigned(declaration, reference, context) ||
		slices.ContainsFunc(taint.FieldWritesTo(declaration, context.File.AsNode(), context.Checker), func(write taint.FieldWrite) bool {
			return len(write.Path) == 1 &&
				(write.Path[0] == nil || (hasMember && *write.Path[0] == member)) &&
				mayPrecede(write.Assignment, reference)
		})
}

func optionAliases(context *model.SecurityRuleContext) map[*ast.Node][]*ast.Node {
	return optionAliasIndexes.InFile(context.Context, func() map[*ast.Node][]*ast.Node {
		aliases := map[*ast.Node][]*ast.Node{}
		// When the object gains another binding, its literal initializer no longer proves its schema.
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			var value *ast.Node
			if ast.IsVariableDeclaration(node) {
				value = node.Initializer()
			} else if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
				value = node.AsBinaryExpression().Right
			}
			reference := securitybindings.StripExpression(value)
			var declaration *ast.Node
			if reference != nil && ast.IsIdentifier(reference) {
				declaration = bindingOf(reference, context.Checker)
			}
			if declaration != nil {
				aliases[declaration] = append(aliases[declaration], node)
			}
			tsx.ForEachChild(node, visit)
		}
		visit(context.File.AsNode())
		return aliases
	})
}

func uncertainOptions(option *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	if len(injection.FieldWritesOf(option, context.Checker)) > 0 {
		return true
	}
	declaration := bindingOf(option, context.Checker)
	return declaration != nil && slices.ContainsFunc(optionAliases(context)[declaration], func(alias *ast.Node) bool {
		return mayPrecede(alias, call)
	})
}

// schemaOption returns the schema property (an ObjectLiteralElementLike) or nil for the TypeScript's undefined; unknown
// is the TypeScript's 'unknown'.
func schemaOption(call *ast.Node, name string, context *model.SecurityRuleContext) (schema *ast.Node, unknown bool) {
	args := injection.PositionalArguments(tsx.Arguments(call))
	if slices.ContainsFunc(args, ast.IsSpreadElement) {
		return nil, true
	}
	option := optionsArgument(args, name, context)
	// A dynamic second argument to loadAll may be an iterator or options. It cannot prove a default.
	second := securitybindings.StripExpression(argumentAt(args, 1))
	if option == nil && second != nil && !ast.IsArrowFunction(second) && !ast.IsFunctionExpression(second) {
		return nil, true
	}
	if option == nil {
		return nil, false
	}
	options := secexposure.ObjectLiteralOf(option, context.Checker)
	if options == nil {
		return nil, true
	}
	if ast.IsIdentifier(option) && uncertainOptions(option, call, context) {
		return nil, true
	}
	schema, schemaUnknown := coresyntaxast.EffectiveProperty(options, "schema", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if schemaUnknown {
		return nil, true
	}
	if schema == nil && hasUnknownPrototype(options) {
		return nil, true
	}
	return schema, false
}

// JsYamlCheck is check of js-yaml.ts (Namespace.check).
func JsYamlCheck(call *ast.Node, context *model.SecurityRuleContext) {
	callee := securitybindings.StripExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && !jsYamlLoaders[callee.Name().Text()] {
		return
	}
	version, hasVersion := installedMajor(context)
	if !hasVersion || (version != 3 && version != 4) {
		return
	}
	binding := context.LibraryCall(call)
	name := injection.CalledExport(binding)
	if binding == nil || binding.Module == nil || *binding.Module != "js-yaml" || name == "" || !jsYamlLoaders[name] {
		return
	}
	if version == 4 && strings.HasPrefix(name, "safe") {
		return
	}
	if referenceWasWritten(callee, context) {
		return
	}
	schema, unknown := schemaOption(call, name, context)
	if unknown {
		return
	}
	var value *ast.Node
	if schema != nil {
		if ast.IsPropertyAssignment(schema) {
			value = schema.Initializer()
		} else if ast.IsShorthandPropertyAssignment(schema) {
			value = injection.InitializerOf(schema.Name(), context.Checker)
		}
	}
	var unsafe bool
	if schema != nil {
		unsafe = value != nil && enablesConstructors(value, version, context)
	} else {
		unsafe = version == 3 && (name == "load" || name == "loadAll")
	}
	if !unsafe {
		return
	}
	context.Report(
		call,
		jsYamlRuleId,
		"This resolved js-yaml loader enables JavaScript-specific construction. Review the required input schema and keep data-only formats at untrusted boundaries.",
		"The source schema is visible. Whether the input is externally controlled requires review.",
		nil,
	)
}
