// Package relevidence holds the evidence that shows a finding of a rule hidden by default. The rule writes the
// sentence, the report and the choice of rules to run compare it, so all three read it here.
package relevidence

// ServerCrash proves that an unhandled stream error matters: it ends a process that serves requests.
const ServerCrash = "This request handler pipes a file or network stream, which reports a failed read, write or download through an `error` event, and no code here listens for it, so one failure becomes an uncaught exception, which ends a Node process by default."

// ShownWhenConfirmed maps a hidden rule to the only confidence reason that shows its findings by default. Such a rule
// runs in every scan.
var ShownWhenConfirmed = map[string]string{"stream-pipe-unhandled-error": ServerCrash}
