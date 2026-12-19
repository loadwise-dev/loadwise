// Port of lib/security/exposure/next-image-config.ts.
// next-image-any-remote-host: `images.remotePatterns` in a Next.js config lets `hostname: '**'`
// match every host, so `/_next/image?url=...` fetches and serves images from any host an attacker
// names within the entry's protocol, port and pathname: a proxy that bills the app for the bandwidth.
// Before Next.js 16 (or with `dangerouslyAllowLocalIP`) it also reaches local addresses.
package exposureprototype

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// NextImageConfigNamespace is the `import * as` namespace of next-image-config.ts (its `checks` export). Registered in
// register.go.
var NextImageConfigNamespace model.SecurityCheckModule

const nextImageRuleId = "next-image-any-remote-host"
const nextImageMessage = "`hostname: '**'` in `images.remotePatterns` lets the Next.js image optimizer fetch and serve images from any host, so anyone can use `/_next/image` as an image proxy for any host the entry's protocol, port and pathname allow (before Next.js 16, local IP addresses too). List the exact hosts (or a `**.your-cdn.com` subdomain pattern) instead."

// `*` matches one host label; `**` matches every host.
const anyHost = "**"

// nextImagePropertyName is propertyName of next-image-config.ts; ok is false where the TS returns undefined.
func nextImagePropertyName(node *ast.Node) (name string, ok bool) {
	if node != nil && ast.IsPropertyAssignment(node) {
		return secexposure.NameText(node.Name())
	}
	return "", false
}

// hostname -> { } -> [ ] -> remotePatterns: -> { } -> images:
func isRemotePatternHost(property *ast.Node) bool {
	pattern := tsx.Parent(property)
	patterns := tsx.Parent(pattern)
	if !ast.IsArrayLiteralExpression(patterns) {
		return false
	}
	remotePatterns := tsx.Parent(patterns)
	if name, ok := nextImagePropertyName(remotePatterns); !ok || name != "remotePatterns" {
		return false
	}
	name, ok := nextImagePropertyName(tsx.Parent(tsx.Parent(remotePatterns)))
	return ok && name == "images"
}

func nextImageCheckProperty(property *ast.Node, context *model.SecurityRuleContext) {
	if name, ok := secexposure.NameText(property.Name()); !ok || name != "hostname" {
		return
	}
	value := unwrap(property.Initializer())
	if !ast.IsStringLiteralLike(value) || value.Text() != anyHost {
		return
	}
	if isRemotePatternHost(property) {
		context.Report(property, nextImageRuleId, nextImageMessage, "", nil)
	}
}
