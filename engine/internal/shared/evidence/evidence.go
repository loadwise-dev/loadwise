// Package evidence holds the evidence that shows a finding of a rule hidden by default. The rule writes the
// sentence, the report and the choice of rules to run compare it, so all three read it here.
package evidence

const (
	RepeatedSearch     = "A loop over dynamic records searches the same data array by key on each iteration."
	DroppedStack       = "The catch logs only the message from an awaited operation and discards the caught error."
	CopiedPrefix       = "Each append creates a new array and copies the entire accumulated prefix."
	FreshProviderValue = "A fresh provider value wraps stable inputs or props on every render of the children it receives."
	HydratedProjection = "The repository hydrates a document only to convert it to a plain object with toObject()."
	EscapedRejection   = "Returning this promise directly bypasses the enclosing catch on rejection."
	DiscardedCause     = "This catch throws a new Error without passing on the caught exception."
	DiscardedRejection = "The caller discards a promise with an unhandled rejection path in the called code."
	NoDeadline         = "This server code awaits an HTTP request to an explicit remote URL without passing a deadline or cancellation signal."
)

// ServerCrash proves that an unhandled stream error matters: it ends a process that serves requests.
const ServerCrash = "This request handler pipes a file or network stream, which reports a failed read, write or download through an `error` event, and no code here listens for it, so one failure becomes an uncaught exception, which ends a Node process by default."

// ShownWhenConfirmed maps a hidden rule to the only confidence reason that shows its findings by default. Such a rule
// runs in every scan.
var ShownWhenConfirmed = map[string]string{
	"array-repeated-find":           RepeatedSearch,
	"error-logged-without-stack":    DroppedStack,
	"stream-pipe-unhandled-error":   ServerCrash,
	"reduce-copy-accumulator":       CopiedPrefix,
	"react-context-value-recreated": FreshProviderValue,
	"mongoose-missing-lean":         HydratedProjection,
	"promise-return-escapes-catch":  EscapedRejection,
	"error-rethrown-without-cause":  DiscardedCause,
	"floating-promise":              DiscardedRejection,
	"http-call-without-timeout":     NoDeadline,
}
