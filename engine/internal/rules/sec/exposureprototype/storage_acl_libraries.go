// Port of lib/security/exposure/storage-acl-libraries.ts.
// storage-object-public-acl beyond upload options: S3 ACL, bucket policy and Block Public Access commands, Google Cloud
// Storage makePublic, ACL and IAM grants, Azure Blob container access and MinIO bucket policies and ACL metadata.
// Every call needs import or type evidence of its library.
package exposureprototype

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/injection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// StorageAclLibrariesNamespace is the `import * as` namespace of storage-acl-libraries.ts (its `checks` export). The
// brief names it Namespace for every file of this package, so it is prefixed with the file stem. Registered in
// register.go.
var StorageAclLibrariesNamespace model.SecurityCheckModule

const storageAclLibrariesRuleId = "storage-object-public-acl"
const storageAclPublicMessage = "This makes the bucket or its objects readable by everyone. Keep storage private and hand out short-lived signed URLs (for example with getSignedUrl)."
const accessBlockMessage = "This turns off S3 Block Public Access, so public ACLs and bucket policies take effect. Keep it on and hand out short-lived presigned URLs."
const maxStorageDepth = 4

const accessRead = "read"
const accessWrite = "write"

func librarySet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

func librarySetUnion(sets ...map[string]bool) map[string]bool {
	union := map[string]bool{}
	for _, set := range sets {
		for name := range set {
			union[name] = true
		}
	}
	return union
}

var s3Modules = librarySet("@aws-sdk/client-s3", "aws-sdk", "aws-sdk/clients/s3")
var gcsModules = librarySet("@google-cloud/storage")
var azureModules = librarySet("@azure/storage-blob")
var minioModules = librarySet("minio")

// Commands (v3) and client methods (v2) whose options carry a canned `ACL`.
var s3AclCalls = librarySet("PutObjectAclCommand", "PutBucketAclCommand", "CreateBucketCommand", "putObjectAcl", "putBucketAcl", "createBucket")
var s3PolicyCalls = librarySet("PutBucketPolicyCommand", "putBucketPolicy")
var s3AccessBlockCalls = librarySet("PutPublicAccessBlockCommand", "putPublicAccessBlock")
var s3AccessBlockDeletes = librarySet("DeletePublicAccessBlockCommand", "deletePublicAccessBlock")
var policyAccessBlockFlags = []string{"BlockPublicPolicy", "RestrictPublicBuckets"}
var gcsEveryone = librarySet("allUsers", "allAuthenticatedUsers")
var gcsEveryoneAdders = librarySet("addAllUsers", "addAllAuthenticatedUsers")
var gcsReadOnlyRoles = librarySet("roles/storage.objectViewer", "roles/storage.legacyObjectReader", "roles/storage.legacyBucketReader")
var azurePublicAccess = librarySet("blob", "container")
var minioUploads = librarySet("putObject", "fPutObject")

// Methods each library check reads, so other calls skip the library lookup.
var gcsMethods = librarySetUnion(librarySet("makePublic", "add", "setPolicy"), gcsEveryoneAdders)
var azureMethods = librarySet("create", "createIfNotExists", "createContainer", "setAccessPolicy")
var minioMethods = librarySetUnion(librarySet("setBucketPolicy"), minioUploads)

// Calls that only read the options or policy object passed to them.
var valueReaders = librarySetUnion(librarySet("stringify"), s3AclCalls, s3PolicyCalls, s3AccessBlockCalls, gcsMethods, azureMethods, minioMethods)
var librariesLocationProperties = librarySet("Bucket", "Key", "bucket", "key", "destination")

var publicWriteActions = []string{
	"s3:putobject",
	"s3:deleteobject",
	"s3:putobjectacl",
	"s3:createbucket",
	"s3:replicateobject",
	"s3:bypassgovernanceretention",
}
var writeActionPattern = jsre.MustCompile(`^s3:(?:put|delete|abort|restore|create|replicate|bypass)`, "")
var readActionPattern = jsre.MustCompile(`^s3:(?:get|list)`, "")
var wildcardActionPattern = jsre.MustCompile(`[?*]`, "")
var gcsWriteRolePattern = jsre.MustCompile(`WRITER|OWNER`, "i")

// The called name: `PutObjectAclCommand` in `new PutObjectAclCommand(...)`, `makePublic` in `file.makePublic()`. ok is
// false where the TS returns undefined.
func storageAclLibrariesCalledName(call *ast.Node) (name string, ok bool) {
	callee := unwrap(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

func receiverOf(call *ast.Node) *ast.Node {
	callee := unwrap(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Expression()
	}
	return nil
}

// True when `expression` is an import from one of `modules`, a value annotated with one of its types, or a value
// created from one through `const` aliases and member calls: `bucket` after `const bucket = new
// Storage().bucket('b')`.
func fromLibrary(expression *ast.Node, modules map[string]bool, context *model.SecurityRuleContext, depth int) bool {
	value := securitybindings.StripExpression(expression)
	if value == nil || depth > maxStorageDepth {
		return false
	}
	if ast.IsCallExpression(value) || ast.IsNewExpression(value) {
		info := context.LibraryCall(value)
		if info != nil && info.Module != nil && modules[*info.Module] {
			return true
		}
		return fromLibrary(receiverOf(value), modules, context, depth+1)
	}
	if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
		binding := securitybindings.DeclaredTypeImport(value, context.Checker)
		if binding != nil && modules[binding.Module] {
			return true
		}
	}
	if ast.IsPropertyAccessExpression(value) {
		return fromLibrary(value.Expression(), modules, context, depth+1)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	imported := securitybindings.ImportedFrom(value, context.Checker)
	if imported != nil {
		return modules[imported.Module]
	}
	return fromLibrary(injection.InitializerOf(value, context.Checker), modules, context, depth+1)
}

func callFromLibrary(call *ast.Node, modules map[string]bool, context *model.SecurityRuleContext) bool {
	info := context.LibraryCall(call)
	if info != nil && info.Module != nil && modules[*info.Module] {
		return true
	}
	return fromLibrary(receiverOf(call), modules, context, 0)
}

// Text naming where the data lives: the receiver (and the `const` it was created from), string arguments and
// Bucket/Key options.
func librariesLocationText(call *ast.Node, context *model.SecurityRuleContext) string {
	var parts []string
	receiver := securitybindings.StripExpression(receiverOf(call))
	if receiver != nil {
		parts = append(parts, nodeText(receiver))
		// `bucket.iam.setPolicy()`: the bucket name sits in the initializer of the chain's root.
		root := receiver
		for ast.IsPropertyAccessExpression(root) || ast.IsCallExpression(root) {
			root = securitybindings.StripExpression(root.Expression())
		}
		if ast.IsIdentifier(root) {
			if created := injection.InitializerOf(root, context.Checker); created != nil {
				parts = append(parts, nodeText(created))
			}
		}
	}
	for _, argument := range tsx.Arguments(call) {
		value := unwrap(argument)
		if ast.IsStringLiteralLike(value) {
			parts = append(parts, value.Text())
		}
		options := secexposure.ObjectLiteralOf(argument, context.Checker)
		if options == nil {
			continue
		}
		for _, property := range options.Properties() {
			if property.Name() == nil {
				continue
			}
			name, ok := secexposure.NameText(property.Name())
			if ast.IsPropertyAssignment(property) && ok && librariesLocationProperties[name] {
				parts = append(parts, nodeText(property.Initializer()))
			}
		}
	}
	return strings.Join(parts, " ")
}

// librariesReport is `report`; message is storageAclPublicMessage unless given.
func librariesReport(node *ast.Node, call *ast.Node, access string, context *model.SecurityRuleContext, message string) {
	looksPublic := access == accessRead && publicAssetsPattern.Test(librariesLocationText(call, context))
	reason := ""
	if looksPublic {
		reason = publicAssetsReason
	}
	context.Report(node, storageAclLibrariesRuleId, message, reason, nil)
}

// Only a string literal: a member such as `settings.PublicRead` can hold any value. ok is false for undefined.
func literalText(expression *ast.Node) (text string, ok bool) {
	value := unwrap(expression)
	if value != nil && ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	return "", false
}

// foundOption is `{ property, value }` of optionProperty.
type foundOption struct {
	property *ast.Node
	value    *ast.Node
}

// The property the SDK reads for `name`; nil when a later spread or computed key may override it.
func optionProperty(literal *ast.Node, name string) *foundOption {
	property, unknown := coresyntaxast.EffectiveProperty(literal, name, nil, 0)
	if unknown || property == nil {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return &foundOption{property: property, value: unwrap(property.Initializer())}
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return &foundOption{property: property, value: property.Name()}
	}
	return nil
}

func optionValue(option *foundOption) *ast.Node {
	if option == nil {
		return nil
	}
	return option.value
}

func constDeclaration(identifier *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	var symbol *ast.Symbol
	if parent := tsx.Parent(identifier); ast.IsShorthandPropertyAssignment(parent) {
		symbol = context.Checker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = context.Checker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	if coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return declaration
	}
	return nil
}

// True when a reference only hands the whole value on: inside literals that end up as an argument of a reading call, or
// as the initializer of another unchanged `const`.
func readsWhole(reference *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	node := reference
	for {
		parent := tsx.Parent(node)
		wraps := ast.IsParenthesizedExpression(parent) ||
			ast.IsAsExpression(parent) ||
			ast.IsNonNullExpression(parent) ||
			ast.IsArrayLiteralExpression(parent) ||
			ast.IsObjectLiteralExpression(parent) ||
			ast.IsShorthandPropertyAssignment(parent) ||
			ast.IsSpreadElement(parent) ||
			ast.IsSpreadAssignment(parent) ||
			(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == node)
		if !wraps {
			break
		}
		node = parent
	}
	parent := tsx.Parent(node)
	if ast.IsCallExpression(parent) || ast.IsNewExpression(parent) {
		name, ok := storageAclLibrariesCalledName(parent)
		return argumentsInclude(parent, node) && ok && valueReaders[name]
	}
	return ast.IsVariableDeclaration(parent) &&
		tsx.Unreparse(parent.Initializer()) == node &&
		ast.IsIdentifier(parent.Name()) &&
		constantInitializer(parent.Name(), context, depth+1) != nil
}

// The initializer of a `const` in this file that nothing can have changed: every other reference only reads it whole. A
// field write, method call or other escape could make the initializer stale.
func constantInitializer(identifier *ast.Node, context *model.SecurityRuleContext, depth int) *ast.Node {
	var declaration *ast.Node
	if depth <= maxStorageDepth {
		declaration = constDeclaration(identifier, context)
	}
	if declaration == nil || declaration.Initializer() == nil || ast.GetSourceFileOfNode(declaration) != context.File {
		return nil
	}
	name := declaration.Name()
	nameText := name.Text()
	changed := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if changed {
			return
		}
		if ast.IsIdentifier(node) && node != name && node.Text() == nameText &&
			constDeclaration(node, context) == declaration && !readsWhole(node, context, depth) {
			changed = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(context.File.AsNode())
	if changed {
		return nil
	}
	return unwrap(declaration.Initializer())
}

// An options object literal, written in place or held by an unchanged `const`.
func optionsLiteral(expression *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := unwrap(expression)
	if value != nil && ast.IsIdentifier(value) {
		value = constantInitializer(value, context, 0)
	}
	if value != nil && ast.IsObjectLiteralExpression(value) {
		return value
	}
	return nil
}

func firstOptions(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	return optionsLiteral(argumentAt(call, 0), context)
}

// A literal value as plain data; nil marks anything not stated literally, including objects with spreads or computed
// keys. The values are a string, a bool, a staticList, a staticObject, a parsed JSON number (float64) or jsonNull.
type staticList []any
type staticObject map[string]any
type jsonNull struct{}

func objectValue(literal *ast.Node, context *model.SecurityRuleContext, depth int) any {
	if !secexposure.IsFullyLiteral(literal) {
		return nil
	}
	result := staticObject{}
	for _, property := range literal.Properties() {
		var name string
		hasName := false
		if property.Name() != nil {
			name, hasName = secexposure.NameText(property.Name())
		}
		if !hasName {
			return nil
		}
		if ast.IsPropertyAssignment(property) {
			result[name] = staticValueOf(property.Initializer(), context, depth+1)
		} else if ast.IsShorthandPropertyAssignment(property) {
			result[name] = staticValueOf(property.Name(), context, depth+1)
		} else {
			return nil
		}
	}
	return result
}

func staticValueOf(expression *ast.Node, context *model.SecurityRuleContext, depth int) any {
	value := unwrap(expression)
	if value == nil || depth > maxStorageDepth*2 {
		return nil
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text()
	}
	if value.Kind == ast.KindTrueKeyword {
		return true
	}
	if secexposure.IsFalse(value) {
		return false
	}
	if ast.IsIdentifier(value) {
		return staticValueOf(constantInitializer(value, context, 0), context, depth+1)
	}
	if ast.IsArrayLiteralExpression(value) {
		elements := value.AsArrayLiteralExpression().Elements.Nodes
		list := make(staticList, len(elements))
		for index, element := range elements {
			if !ast.IsSpreadElement(element) {
				list[index] = staticValueOf(element, context, depth+1)
			}
		}
		return list
	}
	if ast.IsObjectLiteralExpression(value) {
		return objectValue(value, context, depth)
	}
	return nil
}

func asRecord(value any) (staticObject, bool) {
	record, ok := value.(staticObject)
	return record, ok
}

func listOf(value any) staticList {
	if list, ok := value.(staticList); ok {
		return list
	}
	return staticList{value}
}

// sameValueZero is the comparison of Array.prototype.includes; objects compare by identity, which two separately
// built values never share.
func sameValueZero(left any, right any) bool {
	switch leftValue := left.(type) {
	case nil:
		return right == nil
	case string:
		rightValue, ok := right.(string)
		return ok && leftValue == rightValue
	case bool:
		rightValue, ok := right.(bool)
		return ok && leftValue == rightValue
	case float64:
		rightValue, ok := right.(float64)
		return ok && leftValue == rightValue
	case jsonNull:
		_, ok := right.(jsonNull)
		return ok
	}
	return false
}

func listIncludes(list staticList, item any) bool {
	for _, candidate := range list {
		if sameValueZero(candidate, item) {
			return true
		}
	}
	return false
}

// fromJSON converts a value parsed by jskit.JSONParse into the static values; JSON null stays distinct from undefined.
func fromJSON(decoded any) any {
	switch value := decoded.(type) {
	case nil:
		return jsonNull{}
	case []any:
		list := make(staticList, len(value))
		for index, item := range value {
			list[index] = fromJSON(item)
		}
		return list
	case *jskit.Map[string, any]:
		record := make(staticObject, value.Len())
		value.Each(func(key string, item any) { record[key] = fromJSON(item) })
		return record
	}
	return decoded
}

// parsePolicyText is `JSON.parse(text)` of a policy string; nil where the text is not JSON.
func parsePolicyText(text string) any {
	decoded, err := jskit.JSONParse(text)
	if err != nil {
		return nil
	}
	return fromJSON(decoded)
}

// The policy document a `Policy` value states: a JSON string, or `JSON.stringify` of a literal.
func policyDocument(expression *ast.Node, context *model.SecurityRuleContext) any {
	value := unwrap(expression)
	if value != nil && ast.IsIdentifier(value) {
		value = constantInitializer(value, context, 0)
	}
	if value == nil {
		return nil
	}
	if ast.IsStringLiteralLike(value) {
		return parsePolicyText(value.Text())
	}
	if !ast.IsCallExpression(value) {
		return nil
	}
	callee := unwrap(value.Expression())
	if callee != nil && nodeText(callee) == "JSON.stringify" {
		return staticValueOf(argumentAt(value, 0), context, 0)
	}
	return nil
}

// actionAccess returns "" where the TS returns undefined.
func actionAccess(action any) string {
	text, ok := action.(string)
	if !ok {
		return ""
	}
	name := jskit.ToLowerCase(text)
	if writeActionPattern.Test(name) {
		return accessWrite
	}
	if wildcardActionPattern.Test(name) {
		for _, candidate := range publicWriteActions {
			if matchesAction(name, candidate) {
				return accessWrite
			}
		}
	}
	if readActionPattern.Test(name) {
		return accessRead
	}
	return ""
}

func grantsEveryone(principal any) bool {
	if text, ok := principal.(string); ok && text == "*" {
		return true
	}
	record, ok := asRecord(principal)
	return ok && listIncludes(listOf(record["AWS"]), "*")
}

func matchesAction(pattern any, action string) bool {
	text, ok := pattern.(string)
	if !ok {
		return true
	}
	return system.GlobExpression(jskit.ToLowerCase(text)).Test(jskit.ToLowerCase(action))
}

func hasKey(record staticObject, key string) bool {
	_, present := record[key]
	return present
}

// An unconditional Deny that can reach anonymous callers overrides a matching Allow. Unknown principals and actions
// count as matching, so the rule stays quiet when it cannot tell.
func deniesEveryone(statement staticObject, action string, resource any) bool {
	if effect, _ := statement["Effect"].(string); effect != "Deny" || hasKey(statement, "Condition") {
		return false
	}
	if hasKey(statement, "NotResource") {
		return false
	}
	if hasKey(statement, "Resource") {
		statementResources := listOf(statement["Resource"])
		if !listIncludes(statementResources, "*") {
			coversAll := true
			for _, item := range listOf(resource) {
				if !listIncludes(statementResources, item) {
					coversAll = false
					break
				}
			}
			if !coversAll {
				return false
			}
		}
	}
	reachesEveryone := hasKey(statement, "NotPrincipal") || statement["Principal"] == nil || grantsEveryone(statement["Principal"])
	// NotAction denies every action except the literal patterns it lists.
	coversAction := false
	if hasKey(statement, "NotAction") {
		coversAction = true
		for _, pattern := range listOf(statement["NotAction"]) {
			if text, ok := pattern.(string); ok && matchesAction(text, action) {
				coversAction = false
				break
			}
		}
	} else {
		for _, pattern := range listOf(statement["Action"]) {
			if matchesAction(pattern, action) {
				coversAction = true
				break
			}
		}
	}
	return reachesEveryone && coversAction
}

// The widest access an unconditional `Allow` to Principal `*` grants that no Deny takes back; a Condition can restrict
// an Allow, so such statements stay quiet. "" is undefined.
func publicPolicyAccess(policy any) string {
	record, ok := asRecord(policy)
	if !ok {
		return ""
	}
	statements := listOf(record["Statement"])
	var records []staticObject
	for _, statement := range statements {
		statementRecord, isRecord := asRecord(statement)
		if _, hasEffect := statementRecord["Effect"].(string); !isRecord || !hasEffect {
			return ""
		}
		records = append(records, statementRecord)
	}
	widest := ""
	for _, statement := range records {
		if effect, _ := statement["Effect"].(string); effect != "Allow" || hasKey(statement, "Condition") {
			continue
		}
		if !grantsEveryone(statement["Principal"]) {
			continue
		}
		for _, candidate := range listOf(statement["Action"]) {
			action, isText := candidate.(string)
			if !isText || anyDenies(records, action, statement["Resource"]) {
				continue
			}
			access := actionAccess(action)
			if access == accessWrite {
				return access
			}
			if access != "" {
				widest = access
			}
		}
	}
	return widest
}

func anyDenies(records []staticObject, action string, resource any) bool {
	for _, other := range records {
		if deniesEveryone(other, action, resource) {
			return true
		}
	}
	return false
}

func accessForAcl(value string) string {
	if readWriteAcls[value] {
		return accessWrite
	}
	return accessRead
}

func checkS3(call *ast.Node, name string, context *model.SecurityRuleContext) {
	options := firstOptions(call, context)
	if s3AccessBlockDeletes[name] {
		librariesReport(call, call, accessRead, context, accessBlockMessage)
		return
	}
	if options == nil {
		return
	}
	if s3AclCalls[name] {
		acl := optionProperty(options, "ACL")
		value, hasValue := literalText(optionValue(acl))
		if acl == nil || !hasValue || !publicS3Acls[value] {
			return
		}
		librariesReport(acl.property, call, accessForAcl(value), context, storageAclPublicMessage)
		return
	}
	if s3PolicyCalls[name] {
		policy := optionProperty(options, "Policy")
		if policy == nil {
			return
		}
		if access := publicPolicyAccess(policyDocument(policy.value, context)); access != "" {
			librariesReport(policy.property, call, access, context, storageAclPublicMessage)
		}
		return
	}
	configuration := optionsLiteral(optionValue(optionProperty(options, "PublicAccessBlockConfiguration")), context)
	if configuration == nil || !secexposure.IsFullyLiteral(configuration) {
		return
	}
	// AWS reads an omitted flag as false. With both policy flags off a public bucket policy takes effect whatever the
	// ACL flags say.
	isOff := func(flag string) bool {
		setting, unknown := secexposure.EffectiveDataProperty(configuration, flag)
		if setting == nil && !unknown {
			return true
		}
		return !unknown && secexposure.IsFalse(setting.Value)
	}
	for _, flag := range policyAccessBlockFlags {
		if !isOff(flag) {
			return
		}
	}
	librariesReport(configuration, call, accessRead, context, accessBlockMessage)
}

func gcsRoleAccess(role string, hasRole bool) string {
	if hasRole && gcsWriteRolePattern.Test(role) {
		return accessWrite
	}
	return accessRead
}

func checkGcs(call *ast.Node, name string, context *model.SecurityRuleContext) {
	receiver := securitybindings.StripExpression(receiverOf(call))
	receiverName := ""
	hasReceiverName := false
	if receiver != nil && ast.IsPropertyAccessExpression(receiver) {
		receiverName, hasReceiverName = receiver.Name().Text(), true
	}
	if name == "makePublic" {
		librariesReport(call, call, accessRead, context, storageAclPublicMessage)
		return
	}
	if gcsEveryoneAdders[name] && hasReceiverName && (receiverName == "readers" || receiverName == "writers" || receiverName == "owners") {
		access := accessWrite
		if receiverName == "readers" {
			access = accessRead
		}
		librariesReport(call, call, access, context, storageAclPublicMessage)
		return
	}
	options := firstOptions(call, context)
	if options == nil {
		return
	}
	if name == "add" && hasReceiverName && receiverName == "acl" {
		entity := optionProperty(options, "entity")
		value, hasValue := literalText(optionValue(entity))
		if entity != nil && hasValue && gcsEveryone[value] {
			role, hasRole := literalText(optionValue(optionProperty(options, "role")))
			librariesReport(entity.property, call, gcsRoleAccess(role, hasRole), context, storageAclPublicMessage)
		}
		return
	}
	if name != "setPolicy" || !hasReceiverName || receiverName != "iam" {
		return
	}
	policy := staticValueOf(options, context, 0)
	var bindings []staticObject
	if record, ok := asRecord(policy); ok {
		for _, binding := range listOf(record["bindings"]) {
			if bindingRecord, isRecord := asRecord(binding); isRecord {
				bindings = append(bindings, bindingRecord)
			}
		}
	}
	var publicBindings []staticObject
	for _, binding := range bindings {
		for _, member := range listOf(binding["members"]) {
			if text, ok := member.(string); ok && gcsEveryone[text] {
				publicBindings = append(publicBindings, binding)
				break
			}
		}
	}
	if len(publicBindings) == 0 {
		return
	}
	readOnly := true
	for _, binding := range publicBindings {
		if role, ok := binding["role"].(string); !ok || !gcsReadOnlyRoles[role] {
			readOnly = false
			break
		}
	}
	access := accessWrite
	if readOnly {
		access = accessRead
	}
	librariesReport(call, call, access, context, storageAclPublicMessage)
}

// `blob` lets anyone read blobs by URL; `container` also lets anyone list them.
func checkAzure(call *ast.Node, name string, context *model.SecurityRuleContext) {
	if name == "setAccessPolicy" {
		access, hasAccess := literalText(argumentAt(call, 0))
		if hasAccess && azurePublicAccess[access] {
			librariesReport(argumentAt(call, 0), call, accessRead, context, storageAclPublicMessage)
		}
		return
	}
	optionsIndex := 0
	if name == "createContainer" {
		optionsIndex = 1
	}
	options := optionsLiteral(argumentAt(call, optionsIndex), context)
	if options == nil {
		return
	}
	access := optionProperty(options, "access")
	value, hasValue := literalText(optionValue(access))
	if access != nil && hasValue && azurePublicAccess[value] {
		librariesReport(access.property, call, accessRead, context, storageAclPublicMessage)
	}
}

func checkMinio(call *ast.Node, name string, context *model.SecurityRuleContext) {
	if name == "setBucketPolicy" {
		if access := publicPolicyAccess(policyDocument(argumentAt(call, 1), context)); access != "" {
			librariesReport(argumentAt(call, 1), call, access, context, storageAclPublicMessage)
		}
		return
	}
	if !minioUploads[name] {
		return
	}
	for _, argument := range tsx.Arguments(call) {
		metadata := optionsLiteral(argument, context)
		if metadata == nil {
			continue
		}
		key, hasKey := "", false
		for _, property := range metadata.Properties() {
			if property.Name() == nil {
				continue
			}
			propertyName, ok := secexposure.NameText(property.Name())
			if ok && jskit.ToLowerCase(propertyName) == "x-amz-acl" {
				key, hasKey = propertyName, true
				break
			}
		}
		if !hasKey {
			continue
		}
		acl := optionProperty(metadata, key)
		value, hasValue := literalText(optionValue(acl))
		if acl != nil && hasValue && publicS3Acls[value] {
			librariesReport(acl.property, call, accessForAcl(value), context, storageAclPublicMessage)
			return
		}
	}
}

func isS3Call(name string) bool {
	return s3AclCalls[name] || s3PolicyCalls[name] || s3AccessBlockCalls[name] || s3AccessBlockDeletes[name]
}

func storageAclLibrariesCheck(call *ast.Node, context *model.SecurityRuleContext) {
	name, ok := storageAclLibrariesCalledName(call)
	if !ok {
		return
	}
	if isS3Call(name) {
		if callFromLibrary(call, s3Modules, context) {
			checkS3(call, name, context)
		}
		return
	}
	if !ast.IsCallExpression(call) {
		return
	}
	if gcsMethods[name] && callFromLibrary(call, gcsModules, context) {
		checkGcs(call, name, context)
		return
	}
	if azureMethods[name] && callFromLibrary(call, azureModules, context) {
		checkAzure(call, name, context)
		return
	}
	if minioMethods[name] && callFromLibrary(call, minioModules, context) {
		checkMinio(call, name, context)
	}
}
