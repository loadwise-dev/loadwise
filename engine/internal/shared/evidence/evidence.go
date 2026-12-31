// Package evidence holds the evidence that shows a finding of a rule hidden by default. The rule writes the
// sentence, the report and the choice of rules to run compare it, so all three read it here. The sentences themselves
// are in ruledata's policy.json.
package evidence

import "github.com/loadwise-dev/loadwise/engine/internal/ruledata"

// ShownWhenConfirmed maps a hidden rule to the only confidence reason that shows its findings by default. Such a rule
// runs in every scan.
var ShownWhenConfirmed = ruledata.Policy().ShownWhenConfirmed

// The sentences the rules write, by what each one proves.
var (
	RepeatedSearch        = ShownWhenConfirmed["array-repeated-find"]
	DroppedStack          = ShownWhenConfirmed["error-logged-without-stack"]
	CopiedPrefix          = ShownWhenConfirmed["reduce-copy-accumulator"]
	FreshProviderValue    = ShownWhenConfirmed["react-context-value-recreated"]
	HydratedProjection    = ShownWhenConfirmed["mongoose-missing-lean"]
	EscapedRejection      = ShownWhenConfirmed["promise-return-escapes-catch"]
	DiscardedCause        = ShownWhenConfirmed["error-rethrown-without-cause"]
	DiscardedRejection    = ShownWhenConfirmed["floating-promise"]
	DroppedCallback       = ShownWhenConfirmed["async-callback-unhandled-rejection"]
	NoDeadline            = ShownWhenConfirmed["http-call-without-timeout"]
	IndependentReads      = ShownWhenConfirmed["serial-awaits-in-literal"]
	PerRequestFileContent = ShownWhenConfirmed["node-sync-fs-in-async"]
	UnboundedDistinctPage = ShownWhenConfirmed["prisma-distinct-in-memory"]
	PagedRelationCount    = ShownWhenConfirmed["prisma-relation-count-in-list"]
	ProcessSessionStore   = ShownWhenConfirmed["session-memory-store"]
	MovedStatefulRows     = ShownWhenConfirmed["vue-index-as-key"]
	UnkeyedStatefulRows   = ShownWhenConfirmed["vue-v-for-missing-key"]
	UnheardLaunchFailure  = ShownWhenConfirmed["child-process-without-error-listener"]
	ThrownSentence        = ShownWhenConfirmed["throw-non-error"]
	UncheckedAnswer       = ShownWhenConfirmed["unguarded-boundary-access"]
	UnreleasedListener    = ShownWhenConfirmed["node-event-listener-leak"]
	// UnneededInstances proves that a request handler pays for Sequelize instances it has no use for.
	UnneededInstances = ShownWhenConfirmed["sequelize-missing-raw"]
	// UnguardedCreate proves that nothing stops a lookup-then-insert pair from inserting twice.
	UnguardedCreate = ShownWhenConfirmed["find-then-create-race"]
	// StrandedExecutor proves that a rejection inside an async Promise executor reaches no one.
	StrandedExecutor = ShownWhenConfirmed["async-promise-executor"]
	// LoggedCrash proves that a process survives an uncaught exception with nothing done about it.
	LoggedCrash = ShownWhenConfirmed["uncaught-exception-continues"]
	// SocketParseCrash proves that another party can end the process with one malformed socket message.
	SocketParseCrash = ShownWhenConfirmed["json-parse-unguarded"]
	// ServerCrash proves that an unhandled stream error matters: it ends a process that serves requests.
	ServerCrash         = ShownWhenConfirmed["stream-pipe-unhandled-error"]
	CountedForExistence = ShownWhenConfirmed["prisma-count-for-existence"]
	DefeatedExpression  = ShownWhenConfirmed["index-unusable-expression"]
	LeadingWildcard     = ShownWhenConfirmed["index-unusable-pattern"]
	UnindexedOwnedRows  = ShownWhenConfirmed["index-missing-filter"]
	EveryAccountListed  = ShownWhenConfirmed["unbounded-list-query"]
	UnindexedOwnerKey   = ShownWhenConfirmed["index-missing-foreign-key"]
)
