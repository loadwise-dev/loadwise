// Port of lib/performance/query-loops/notification-email-apis.ts.
package queryloopsguard

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// Transactional email APIs. Resend and Postmark batch calls take a full payload per message, so
// they fit any loop. Mailgun batches one message to many recipients and varies it only through
// recipient variables, so whether it fits depends on how much the content differs.
func emailAPIProviders() []Provider {
	return []Provider{
		{
			Label:    "Resend email",
			Packages: []string{"resend/"},
			// `create` is an alias of `send`; other Resend resources (broadcasts, events) reuse both names.
			Methods: jskit.NewSet("send", "create"),
			Owners:  jskit.NewSet("Emails"),
			Batch:   "`resend.batch.send(emails)` (up to 100 emails per call)",
			Level:   "default",
		},
		{
			Label:    "Postmark email",
			Packages: []string{"postmark/"},
			Methods:  jskit.NewSet("sendEmail", "sendEmailWithTemplate"),
			Batch:    "`client.sendEmailBatch(messages)` or `sendEmailBatchWithTemplates(messages)` (up to 500 per call)",
			Level:    "default",
		},
		{
			Label:            "Mailgun messages.create",
			Packages:         []string{"mailgun.js/"},
			Methods:          jskit.NewSet("create"),
			Owners:           jskit.NewSet("MessagesClient", "IMessagesClient"),
			Batch:            "one message to up to 1,000 recipients, with `recipient-variables` for the values that differ per recipient",
			Level:            "contextual",
			ContextualReason: "Mailgun messages.create batches one message to many recipients, so it replaces the loop only when the per-recipient differences fit in `recipient-variables`; messages whose content differs in other ways still need one call each.",
		},
	}
}
