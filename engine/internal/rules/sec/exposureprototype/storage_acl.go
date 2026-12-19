// Port of lib/security/exposure/storage-acl.ts.
// storage-object-public-acl: an S3 or Google Cloud Storage upload makes the object readable by
// everyone. Bucket-level and other library calls live in storage-acl-libraries.ts.
package exposureprototype

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// StorageAclNamespace is the `import * as` namespace of storage-acl.ts (its `checks` export). Registered in
// register.go.
var StorageAclNamespace model.SecurityCheckModule

const storageAclRuleId = "storage-object-public-acl"
const storageAclMessage = "This upload makes the stored object publicly readable. Keep objects private and hand out short-lived presigned URLs (for example with getSignedUrl)."
const publicAssetsReason = "The key or bucket name suggests public assets, so a public object may be intended. Confirm nothing private is stored here."

var uploadCallNames = map[string]bool{
	"upload":                       true,
	"putObject":                    true,
	"createMultipartUpload":        true,
	"copyObject":                   true,
	"copy":                         true,
	"save":                         true,
	"createWriteStream":            true,
	"PutObjectCommand":             true,
	"CreateMultipartUploadCommand": true,
	"CopyObjectCommand":            true,
	"Upload":                       true,
}
var publicS3Acls = map[string]bool{"public-read": true, "public-read-write": true, "PublicRead": true, "PublicReadWrite": true}
var readWriteAcls = map[string]bool{"public-read-write": true, "PublicReadWrite": true, "publicReadWrite": true}
var publicGcsAcls = map[string]bool{"publicRead": true, "publicReadWrite": true}

// Keys, bucket names and destinations that are meant to be served openly.
var publicAssetsPattern = jsre.MustCompile(`(?:^|[^a-z])(?:public|assets?|static|avatars?|thumbnails?)(?:[^a-z]|$)`, "i")
var storageAclLocationProperties = map[string]bool{"Key": true, "key": true, "Bucket": true, "bucket": true, "destination": true}

// calledName of storage-acl.ts; ok is false where the TS returns undefined.
func calledName(call *ast.Node) (name string, ok bool) {
	callee := unwrap(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text(), true
	}
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

// The upload call that receives this property through nested option objects (`Upload({ params: {
// ACL } })`).
func enclosingUploadCall(property *ast.Node) *ast.Node {
	node := tsx.Parent(property)
	for node != nil && (ast.IsObjectLiteralExpression(node) || ast.IsPropertyAssignment(node)) {
		node = tsx.Parent(node)
	}
	if node == nil || !(ast.IsCallExpression(node) || ast.IsNewExpression(node)) {
		return nil
	}
	if name, ok := calledName(node); ok && uploadCallNames[name] {
		return node
	}
	return nil
}

// aclName; ok is false where the TS returns undefined.
func aclName(value *ast.Node) (name string, ok bool) {
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if ast.IsPropertyAccessExpression(value) {
		return value.Name().Text(), true
	}
	return "", false
}

func isPublicAcl(property *ast.Node) bool {
	value := unwrap(property.Initializer())
	propertyName, _ := secexposure.NameText(property.Name())
	acl, hasAcl := aclName(value)
	if propertyName == "ACL" {
		return hasAcl && publicS3Acls[acl]
	}
	if propertyName == "predefinedAcl" {
		return hasAcl && publicGcsAcls[acl]
	}
	return propertyName == "public" && value.Kind == ast.KindTrueKeyword
}

// Text naming where the object goes: the sibling Key/Bucket/destination options and the call's
// receiver.
func locationText(property *ast.Node, call *ast.Node) string {
	receiver := ""
	if ast.IsCallExpression(call) {
		receiver = nodeText(tsx.Unreparse(call.Expression()))
	}
	parts := []string{receiver}
	for node := tsx.Parent(property); node != nil && node != call; node = tsx.Parent(node) {
		if !ast.IsObjectLiteralExpression(node) {
			continue
		}
		for _, sibling := range node.Properties() {
			if !ast.IsPropertyAssignment(sibling) {
				continue
			}
			if name, ok := secexposure.NameText(sibling.Name()); ok && storageAclLocationProperties[name] {
				parts = append(parts, nodeText(tsx.Unreparse(sibling.Initializer())))
			}
		}
	}
	return strings.Join(parts, " ")
}

func storageAclCheckProperty(property *ast.Node, context *model.SecurityRuleContext) {
	if !isPublicAcl(property) {
		return
	}
	// A later duplicate key, spread or computed key can override the ACL the SDK receives.
	name, hasName := secexposure.NameText(property.Name())
	if !hasName {
		return
	}
	if effective, unknown := coresyntaxast.EffectiveProperty(tsx.Parent(property), name, nil, 0); unknown || effective != property {
		return
	}
	call := enclosingUploadCall(property)
	if call == nil {
		return
	}
	acl, hasAcl := aclName(unwrap(property.Initializer()))
	isReadWrite := hasAcl && readWriteAcls[acl]
	looksPublic := !isReadWrite && publicAssetsPattern.Test(locationText(property, call))
	reason := ""
	if looksPublic {
		reason = publicAssetsReason
	}
	context.Report(property, storageAclRuleId, storageAclMessage, reason, nil)
}
