// Package evidence holds the evidence that shows a finding of a rule hidden by default. The rule writes the
// sentence, the report and the choice of rules to run compare it, so all three read it here. The sentences themselves
// are in ruledata's policy.json.
package evidence

import "github.com/loadwise-dev/loadwise/engine/internal/ruledata"

// ShownWhenConfirmed maps hidden rules to the evidence required for default visibility.
// A separate proof can show another kind of failure without accepting every confirmed finding.
var ShownWhenConfirmed = ruledata.Policy().ShownWhenConfirmed
var AdditionalConfirmation = ruledata.Policy().AdditionalConfirmation

// Matches is shared by the early scan filter, ID assignment and final reporting.
// A second proof cannot make a new rule eligible, and a missing reason never matches.
func Matches(ruleID, reason string) bool {
	primary := ShownWhenConfirmed[ruleID]
	return primary != "" && reason != "" && (reason == primary || reason == AdditionalConfirmation[ruleID])
}

// The sentences the rules write, by what each one proves.
var (
	ExternalListReads          = ShownWhenConfirmed["sequential-http-in-loop"]
	StaleFetchResult           = ShownWhenConfirmed["react-fetch-in-effect-no-abort"]
	ElectronWindowUpdate       = ShownWhenConfirmed["node-sync-process-in-async"]
	RequestSyncHelper          = ShownWhenConfirmed["node-sync-crypto-in-async"]
	WholeResponseDecompression = ShownWhenConfirmed["node-sync-compression-in-async"]
	PerElementMeasurement      = ShownWhenConfirmed["dom-layout-thrashing"]
	ListenerGeometrySweep      = ShownWhenConfirmed["dom-unthrottled-scroll-resize"]
	WrongListenerTarget        = ShownWhenConfirmed["react-missing-cleanup"]
	PartitionMembership        = ShownWhenConfirmed["array-repeated-membership"]
	MappedArrayConcat          = ShownWhenConfirmed["loop-copy-accumulator"]
	UnsetSwitchResult          = ShownWhenConfirmed["switch-not-exhaustive"]
	NullBodyDestructure        = ShownWhenConfirmed["unchecked-json-cast"]
	BlockedModuleEntry         = ShownWhenConfirmed["frontend-render-blocking-script"]
	RepeatedLiteralList        = ShownWhenConfirmed["json-stringify-in-loop"]
	NestedFilter               = ShownWhenConfirmed["filter-for-existence"]
	UnreleasedVueResize        = ShownWhenConfirmed["vue-watch-missing-cleanup"]
	PreferenceReset            = ShownWhenConfirmed["parse-failure-resets-file"]
	RepeatedSearch             = ShownWhenConfirmed["array-repeated-find"]
	DroppedStack               = ShownWhenConfirmed["error-logged-without-stack"]
	CopiedPrefix               = ShownWhenConfirmed["reduce-copy-accumulator"]
	FreshProviderValue         = ShownWhenConfirmed["react-context-value-recreated"]
	HydratedProjection         = ShownWhenConfirmed["mongoose-missing-lean"]
	EscapedRejection           = ShownWhenConfirmed["promise-return-escapes-catch"]
	DiscardedCause             = ShownWhenConfirmed["error-rethrown-without-cause"]
	DiscardedRejection         = ShownWhenConfirmed["floating-promise"]
	DroppedCallback            = ShownWhenConfirmed["async-callback-unhandled-rejection"]
	NoDeadline                 = ShownWhenConfirmed["http-call-without-timeout"]
	IndependentReads           = ShownWhenConfirmed["serial-awaits-in-literal"]
	PerRequestFileContent      = ShownWhenConfirmed["node-sync-fs-in-async"]
	UnboundedDistinctPage      = ShownWhenConfirmed["prisma-distinct-in-memory"]
	PagedRelationCount         = ShownWhenConfirmed["prisma-relation-count-in-list"]
	ProcessSessionStore        = ShownWhenConfirmed["session-memory-store"]
	MovedStatefulRows          = ShownWhenConfirmed["vue-index-as-key"]
	UnkeyedStatefulRows        = ShownWhenConfirmed["vue-v-for-missing-key"]
	UnheardLaunchFailure       = ShownWhenConfirmed["child-process-without-error-listener"]
	ThrownSentence             = ShownWhenConfirmed["throw-non-error"]
	UncheckedAnswer            = ShownWhenConfirmed["unguarded-boundary-access"]
	UnreleasedListener         = ShownWhenConfirmed["node-event-listener-leak"]
	// UnneededInstances proves that a request handler pays for Sequelize instances it has no use for.
	UnneededInstances = ShownWhenConfirmed["sequelize-missing-raw"]
	// UnguardedCreate proves that nothing stops a lookup-then-insert pair from inserting twice.
	UnguardedCreate = ShownWhenConfirmed["find-then-create-race"]
	// StrandedExecutor proves that a rejection inside an async Promise executor reaches no one.
	StrandedExecutor = ShownWhenConfirmed["async-promise-executor"]
	// TruthyFilter identifies a promise returned to a synchronous filter.
	TruthyFilter = ShownWhenConfirmed["async-array-predicate"]
	// SkippedFileClose identifies cleanup skipped by a rejected read or write.
	SkippedFileClose = ShownWhenConfirmed["file-handle-not-closed"]
	// GraphQLListRead ties the service query to an individual parent key.
	GraphQLListRead = ShownWhenConfirmed["graphql-n-plus-one-resolver"]
	// SerialRowRead ties a sequential service lookup to the loop row.
	SerialRowRead         = ShownWhenConfirmed["service-query-in-loop"]
	SerialORMRead         = ShownWhenConfirmed["orm-query-in-loop"]
	PrismaSerialRowRead   = ShownWhenConfirmed["prisma-query-in-loop"]
	DetachedDatabaseBatch = ShownWhenConfirmed["unbounded-promise-all"]
	UnsettledExecutor     = ShownWhenConfirmed["swallowed-error"]
	UnusedListColumn      = ShownWhenConfirmed["list-query-overfetch"]
	// LoggedCrash proves that a process survives an uncaught exception with nothing done about it.
	LoggedCrash = ShownWhenConfirmed["uncaught-exception-continues"]
	// SocketParseCrash proves that another party can end the process with one malformed socket message.
	SocketParseCrash       = ShownWhenConfirmed["json-parse-unguarded"]
	RawPostBody            = AdditionalConfirmation["json-parse-unguarded"]
	PrismaDependentCreates = AdditionalConfirmation["prisma-query-in-loop"]
	// ServerCrash proves that an unhandled stream error matters: it ends a process that serves requests.
	ServerCrash         = ShownWhenConfirmed["stream-pipe-unhandled-error"]
	CursorStreamCrash   = AdditionalConfirmation["stream-pipe-unhandled-error"]
	CountedForExistence = ShownWhenConfirmed["prisma-count-for-existence"]
	DefeatedExpression  = ShownWhenConfirmed["index-unusable-expression"]
	LeadingWildcard     = ShownWhenConfirmed["index-unusable-pattern"]
	UnindexedOwnedRows  = ShownWhenConfirmed["index-missing-filter"]
	EveryAccountListed  = ShownWhenConfirmed["unbounded-list-query"]
	UnindexedOwnerKey   = ShownWhenConfirmed["index-missing-foreign-key"]
)
