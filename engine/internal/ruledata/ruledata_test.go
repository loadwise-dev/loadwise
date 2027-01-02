package ruledata_test

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
)

func keys(t *testing.T, file, table string) []string {
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(ruledata.Raw(file), &parsed); err != nil {
		t.Fatal(err)
	}
	if table != "" {
		var inner map[string]json.RawMessage
		if err := json.Unmarshal(parsed[table], &inner); err != nil {
			t.Fatalf("%s %s: %v", file, table, err)
		}
		parsed = inner
	}
	return slices.Sorted(maps.Keys(parsed))
}

// Rule ids are plain strings in the data, so only this test catches a misspelled one.
func TestEveryNamedRuleIsRegistered(t *testing.T) {
	policy, rules := ruledata.Policy(), &data.Get().Rules
	named := slices.Concat(policy.DefaultAdmittedRules, policy.ReviewFirstRules, policy.SecretRules,
		[]string{policy.DependencyRule}, slices.Collect(maps.Keys(policy.ShownWhenConfirmed)),
		slices.Collect(maps.Keys(policy.AdditionalConfirmation)), policy.UndismissableRules,
		keys(t, "examples/accessibility.json", ""))
	for file, tables := range map[string][]string{
		"examples/performance.json":     {"examples", "polyglot", "mongooseIndexExamples", "standalone"},
		"examples/reliability.json":     {"examples", "polyglot"},
		"examples/security.json":        {"examples", "polyglot"},
		"examples/maintainability.json": {"editor", "report"},
	} {
		for _, table := range tables {
			named = append(named, keys(t, file, table)...)
		}
	}
	for _, ruleID := range named {
		if rules.PillarOf(ruleID) == "" {
			t.Errorf("unknown rule id %q in the rule data", ruleID)
		}
	}
}

// A rule whose sentence is read by a misspelled id would write an empty reason.
func TestEvidenceSentencesComeFromThePolicy(t *testing.T) {
	sentences := []string{evidence.RepeatedSearch, evidence.DroppedStack, evidence.CopiedPrefix, evidence.FreshProviderValue,
		evidence.HydratedProjection, evidence.EscapedRejection, evidence.DiscardedCause, evidence.DiscardedRejection,
		evidence.DroppedCallback, evidence.NoDeadline, evidence.IndependentReads, evidence.PerRequestFileContent,
		evidence.UnboundedDistinctPage, evidence.PagedRelationCount, evidence.ProcessSessionStore, evidence.MovedStatefulRows,
		evidence.UnkeyedStatefulRows, evidence.UnheardLaunchFailure, evidence.ThrownSentence, evidence.UncheckedAnswer,
		evidence.UnreleasedListener, evidence.UnneededInstances, evidence.UnguardedCreate, evidence.StrandedExecutor,
		evidence.TruthyFilter, evidence.SkippedFileClose,
		evidence.GraphQLListRead,
		evidence.SerialRowRead, evidence.SerialORMRead, evidence.PrismaSerialRowRead, evidence.UnusedListColumn,
		evidence.DetachedDatabaseBatch, evidence.UnsettledExecutor,
		evidence.PartitionMembership, evidence.MappedArrayConcat, evidence.UnsetSwitchResult,
		evidence.NullBodyDestructure, evidence.BlockedModuleEntry,
		evidence.ExternalListReads, evidence.StaleFetchResult, evidence.ElectronWindowUpdate, evidence.RequestSyncHelper,
		evidence.WholeResponseDecompression, evidence.PerElementMeasurement, evidence.ListenerGeometrySweep, evidence.WrongListenerTarget,
		evidence.LoggedCrash, evidence.SocketParseCrash, evidence.ServerCrash, evidence.CountedForExistence,
		evidence.DefeatedExpression, evidence.LeadingWildcard, evidence.UnindexedOwnedRows, evidence.EveryAccountListed,
		evidence.UnindexedOwnerKey,
		evidence.NestedFilter, evidence.UnreleasedVueResize, evidence.PreferenceReset, evidence.RepeatedLiteralList,
		evidence.UncheckedRequestHost, evidence.BareCredentialCookie, evidence.UnlimitedCredentialCheck, evidence.GuessableCredential,
		evidence.UnhashedPasswordWrite, evidence.LoggedCredential, evidence.UnrestrictedRedirect, evidence.ClientShapedQuery,
		evidence.ExponentialRegex, evidence.RootByDefaultImage, evidence.UnlockedInstall,
		evidence.UnversionedBaseImage, evidence.ShippedSecretFile, evidence.SharedComposeKey, evidence.OutsiderTextInScript,
		evidence.AdminPortOpenToAll, evidence.LegacyProtocolAllowed, evidence.RequestRunAsCode, evidence.UnexpiringSubjectToken,
		evidence.UnpinnedPublicKey, evidence.BrokenPasswordDigest, evidence.UnconditionalTLSBypass, evidence.AnonymousModelSpend,
		evidence.UntrustedVmCode, evidence.DurableSecretInURL, evidence.SignInCredentialInWebStorage, evidence.DatabaseErrorInResponse,
		evidence.CredentialPostedToAnyOrigin, evidence.AnyOriginReflectedWithCredentials, evidence.OriginPatternAdmitsOtherHosts, evidence.PageTemplatesUnescaped,
		evidence.ErrorStackInResponse, evidence.RequestDTOKeepsExtraFields}
	// Every SQL text rule shares one sentence.
	for _, sentence := range ruledata.Policy().ShownWhenConfirmed {
		if sentence == evidence.RequestTextInSQL {
			sentences = append(sentences, sentence)
		}
	}
	if slices.Contains(sentences, "") || len(sentences) != len(ruledata.Policy().ShownWhenConfirmed) {
		t.Fatal("a sentence of the evidence package and the policy differ")
	}
}

// The source checkers keep their own list of what a review comment may not accept.
func TestSourceReviewProtectionIsInThePolicy(t *testing.T) {
	protected := ruledata.Policy().UndismissableRules
	for ruleID := range data.Get().Rules.ByRule {
		if reportcontext.ReviewProtected(ruleID) && !slices.Contains(protected, ruleID) {
			t.Errorf("%s rejects review comments but the policy does not list it", ruleID)
		}
	}
}
