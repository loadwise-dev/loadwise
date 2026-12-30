package queryloopsguard

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestNotificationProviderSelection(t *testing.T) {
	all := providers()
	byMethod := providersByMethod()
	for method, candidates := range byMethod {
		index := 0
		for _, provider := range all {
			if !provider.Methods.Has(method) {
				continue
			}
			if index >= len(candidates) || candidates[index].Label != provider.Label {
				t.Fatalf("%s: expected %s at index %d", method, provider.Label, index)
			}
			index++
		}
		if index != len(candidates) {
			t.Fatalf("%s: unexpected provider count %d, want %d", method, len(candidates), index)
		}
	}
	for _, test := range []struct {
		name, path, want string
	}{
		{"send", "firebase-admin/lib/messaging.d.ts", "firebase-admin messaging"},
		{"send", "firebase-admin-other/lib/messaging.d.ts", ""},
		{"create", "twilio/rest/api/message.d.ts", "Twilio messages.create"},
		{"create", "twilio/rest/api/broadcast.d.ts", ""},
		{"publish", "aws-sdk/clients/sns.d.ts", "AWS SNS publish"},
		{"publish", "aws-sdk/clients/ses.d.ts", ""},
		{"sendEmail", "aws-sdk/clients/ses.d.ts", "AWS SES send"},
		{"sendEmail", "postmark/index.d.ts", "Postmark email"},
		{"sendEmail", "Postmark/index.d.ts", ""},
	} {
		var label string
		for _, provider := range byMethod[test.name] {
			if matchesProvider(provider, nil, test.name, test.path, nil) {
				label = provider.Label
				break
			}
		}
		if label != test.want {
			t.Errorf("%s in %s: got %q, want %q", test.name, test.path, label, test.want)
		}
	}
	email := emailAPIProviders()
	if !email[0].Owners.Has("Emails") || email[0].Owners.Has("Broadcasts") || !email[2].Owners.Has("IMessagesClient") {
		t.Error("wrong email provider owners")
	}
	if !strings.Contains(contextualReason(&email[2]), "recipient-variables") || !strings.HasPrefix(contextualReason(&all[5]), "AWS SES send has no batch call") {
		t.Error("wrong contextual reason")
	}
	if !wrapperName.Test("queueNOTIFication") || wrapperName.Test("logEvent") {
		t.Error("unexpected wrapper match")
	}
}

func TestNotificationAndQueueLabels(t *testing.T) {
	const fileName = "/send.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName},
		"  service.通知(); enqueue(); (this.jobs as Queue); new Queue();", core.ScriptKindTS)
	statements := file.Statements.Nodes
	callee := statements[0].Expression().Expression()
	if calledName(callee) != "通知" || calledName(statements[1].Expression().Expression()) != "enqueue" {
		t.Fatal("unexpected call name")
	}
	if queueLabel(statements[2].Expression()) != "jobs" || queueLabel(statements[3].Expression()) != "queue" {
		t.Fatal("unexpected queue label")
	}
	provider := &emailAPIProviders()[0]
	if !strings.HasPrefix(directMessage(provider, callee), "`service.通知()` sends one Resend email message per item,") ||
		!strings.HasPrefix(wrappedMessage(provider, callee), "`service.通知()` sends one Resend email message per item through a project helper,") ||
		!strings.HasSuffix(wrappedMessage(provider, callee), provider.Batch+". "+personalisationNote) {
		t.Fatal("unexpected message text")
	}
}
