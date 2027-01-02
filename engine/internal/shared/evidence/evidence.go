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
	// UncheckedRequestHost proves that a caller picks the host and nothing on the way can refuse it.
	UncheckedRequestHost = ShownWhenConfirmed["ssrf-request-url"]
	// BareCredentialCookie proves that nothing in the call or its library adds a flag to a credential cookie.
	BareCredentialCookie = ShownWhenConfirmed["cookie-missing-security-flags"]

	// UnlimitedCredentialCheck, GuessableCredential, UnhashedPasswordWrite and LoggedCredential prove security findings.
	UnlimitedCredentialCheck = ShownWhenConfirmed["auth-route-without-rate-limit"]
	GuessableCredential      = ShownWhenConfirmed["insecure-random-for-secret"]
	UnhashedPasswordWrite    = ShownWhenConfirmed["plaintext-password-storage"]
	LoggedCredential         = ShownWhenConfirmed["secret-in-log"]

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
	// UnrestrictedRedirect is a redirect whose target is a request value that nothing examines.
	UnrestrictedRedirect = ShownWhenConfirmed["open-redirect"]
	// ClientShapedQuery is a MongoDB query that takes a request field with no conversion or schema check.
	ClientShapedQuery = ShownWhenConfirmed["nosql-operator-injection"]
	// ExponentialRegex is request text on a pattern with nested repetition and no visible length check.
	ExponentialRegex = ShownWhenConfirmed["regex-catastrophic-backtracking"]
	// RequestTextInSQL is a request value written into SQL text; every SQL text rule shares the sentence.
	RequestTextInSQL = ShownWhenConfirmed["sequelize-dynamic-query-text"]
	// Proofs for the file checks and request code, by what each one shows.
	RootByDefaultImage    = ShownWhenConfirmed["dockerfile-runs-as-root"]
	UnlockedInstall       = ShownWhenConfirmed["dockerfile-npm-install"]
	UnversionedBaseImage  = ShownWhenConfirmed["dockerfile-unpinned-base-image"]
	ShippedSecretFile     = ShownWhenConfirmed["dockerfile-secret-in-build"]
	SharedComposeKey      = ShownWhenConfirmed["compose-hardcoded-secret"]
	OutsiderTextInScript  = ShownWhenConfirmed["github-actions-script-injection"]
	AdminPortOpenToAll    = ShownWhenConfirmed["terraform-admin-port-open-to-world"]
	LegacyProtocolAllowed = ShownWhenConfirmed["web-server-legacy-tls"]
	RequestRunAsCode      = ShownWhenConfirmed["code-injection"]
	// UnexpiringSubjectToken is a signed token that names a person or account and never expires.
	UnexpiringSubjectToken = ShownWhenConfirmed["jwt-sign-without-expiry"]
	// UnpinnedPublicKey is a verification by an old `jsonwebtoken` with a public key or key lookup and no algorithm list.
	UnpinnedPublicKey = ShownWhenConfirmed["jwt-verify-without-algorithms"]
	// BrokenPasswordDigest is a password hashed with MD5 or SHA-1.
	BrokenPasswordDigest = ShownWhenConfirmed["weak-password-hash"]
	// UnconditionalTLSBypass is disabled verification that no caller or user setting chooses.
	UnconditionalTLSBypass = ShownWhenConfirmed["tls-verification-disabled"]
	AnonymousModelSpend    = ShownWhenConfirmed["server-action-missing-auth"]
	UntrustedVmCode        = ShownWhenConfirmed["vm-sandbox-escape"]
	Vm2Sandbox             = AdditionalConfirmation["vm-sandbox-escape"]
	// DurableSecretInURL rests on a parameter name that only a long-lived credential has.
	DurableSecretInURL = ShownWhenConfirmed["secret-in-url-query"]
	// SignInCredentialInWebStorage rests on the stored value being named as a token or password.
	SignInCredentialInWebStorage = ShownWhenConfirmed["frontend-storage-secret-token"]
	// DatabaseErrorInResponse ties the sent error to an awaited database client call or a driver error type.
	DatabaseErrorInResponse = ShownWhenConfirmed["database-error-in-response"]
	// CredentialPostedToAnyOrigin rests on a credential the receiving window does not already hold.
	CredentialPostedToAnyOrigin = ShownWhenConfirmed["postmessage-missing-origin-check"]
	// AnyOriginReflectedWithCredentials rests on CORS options that accept every origin and allow credentials.
	AnyOriginReflectedWithCredentials = ShownWhenConfirmed["cors-credentials-any-origin"]
	// OriginPatternAdmitsOtherHosts rests on the pattern deciding a credentialed or tested request origin.
	OriginPatternAdmitsOtherHosts = ShownWhenConfirmed["cors-origin-regex-unanchored"]
	// PageTemplatesUnescaped ties the disabled escaping to an engine that renders web pages.
	PageTemplatesUnescaped = ShownWhenConfirmed["template-autoescape-disabled"]
	// ErrorStackInResponse proves that an error's own stack, or the middleware that sends it, is unguarded.
	ErrorStackInResponse = ShownWhenConfirmed["error-stack-in-response"]
	// RequestDTOKeepsExtraFields ties a pipe without whitelist to a class-validator request body.
	RequestDTOKeepsExtraFields = ShownWhenConfirmed["nest-validation-without-whitelist"]
)
