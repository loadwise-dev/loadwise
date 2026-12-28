package authcryptosecrets

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const certificateProbeReason = "The connection only reads the server's certificate and sends no data."

var certificateReaders = jskit.SetOf("getPeerCertificate", "getPeerX509Certificate")
var connectionFacts = jskit.SetOf("authorized", "authorizationError", "getProtocol", "getCipher", "destroy", "setTimeout")
var dataEvents = jskit.SetOf("data", "readable")

// isCertificateProbe accepts `const socket = tls.connect({ rejectUnauthorized: false })` when every use of the socket
// reads its certificate or closes it: a certificate cannot be inspected before a connection that accepts it.
func isCertificateProbe(property *ast.Node, context *model.SecurityRuleContext) bool {
	options := tsx.Parent(property)
	call := tsx.Parent(options)
	if !ast.IsObjectLiteralExpression(options) || !ast.IsCallExpression(call) || !slices.Contains(tsx.Arguments(call), options) ||
		!isTlsConnect(call, context) {
		return false
	}
	declaration := tsx.Parent(call)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) || !coresyntaxast.IsImmutableVariable(declaration) {
		return false
	}
	readsCertificate := false
	for _, socket := range coresyntaxast.ReferencesOf(declaration.Name(), context.File.AsNode(), context.Checker) {
		member := tsx.Parent(socket)
		if !ast.IsPropertyAccessExpression(member) || member.Expression() != socket {
			return false
		}
		if certificateReaders[member.Name().Text()] {
			readsCertificate = true
		} else if !sendsNothing(member) {
			return false
		}
	}
	return readsCertificate
}

func isTlsConnect(call *ast.Node, context *model.SecurityRuleContext) bool {
	imported := coresyntaxast.ImportedMember(call.Expression(), context.Checker)
	return imported != nil && imported.Module == "tls" && imported.Exported != nil && *imported.Exported == "connect"
}

// sendsNothing reports whether a use of the socket member neither writes to the connection nor reads what the server sent.
func sendsNothing(member *ast.Node) bool {
	name := member.Name().Text()
	if connectionFacts[name] {
		return true
	}
	call := tsx.Parent(member)
	if !ast.IsCallExpression(call) || call.Expression() != member {
		return false
	}
	arguments := tsx.Arguments(call)
	if name == "end" {
		return len(arguments) == 0
	}
	if (name != "on" && name != "once") || len(arguments) == 0 {
		return false
	}
	event := securitybindings.StripExpression(arguments[0])
	return ast.IsStringLiteralLike(event) && !dataEvents[event.Text()]
}
