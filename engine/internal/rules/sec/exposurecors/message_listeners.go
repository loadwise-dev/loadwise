// Port of lib/security/exposure/message-listeners.ts.
package exposurecors

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/exposurefrontend"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
)

// The postmessage-missing-origin-check report shared by every window message listener form, and
// the Angular `@HostListener('window:message', [...])` form.
const listenerMessage = "This `message` listener reads `event.data` without checking `event.origin` or `event.source`, so any window or iframe can send it spoofed messages. Compare `event.origin` with the expected origin before using the data."

func reportMessageListener(node *ast.Node, context *model.SecurityRuleContext, finding *exposurefrontend.MessageAdvisory) {
	if finding == nil {
		return
	}
	reason := ""
	if finding.Advisory != nil {
		reason = *finding.Advisory
	}
	context.Report(node, "postmessage-missing-origin-check", listenerMessage, reason, nil)
}

func checkHostMessageListener(call *ast.Node, context *model.SecurityRuleContext) {
	listener := secexposure.HostMessageListener(call, context.Checker)
	if listener == nil {
		return
	}
	finding := &exposurefrontend.MessageAdvisory{}
	if listener.Kind != secexposure.HostMessageListenerKindDataOnly {
		finding = exposurefrontend.AssessMessageMethod(listener.Handler, context.Checker, listener.EventIndex)
	}
	reportMessageListener(call, context, finding)
}
