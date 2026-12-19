// Port of lib/security/rule-ids.ts.
//
// Plain data, so every command can validate --ignore against security ids without loading rule
// code. Each group lists its own ids in <group>/rule-ids.cjs; this file only merges them.
package coreproject

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/injection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestforgeryupload"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
)

// RuleInfo is the TS interface RuleInfo.
type RuleInfo struct {
	Group string
	Needs string
}

// Namespace is the module's export list (`import * as ruleIds`). Go has no mutable module constants, so RuleIDs
// builds it. ImpactByRule and RuleInfo keep the insertion order of the TypeScript records.
type Namespace struct {
	SecurityRules []string
	PolyglotRules []string
	RuleInfo      *jskit.Map[string, RuleInfo]
	ImpactByRule  *jskit.Map[string, model.ImpactLevel]
	ContractRules *jskit.Set[string]
	MovedRules    []string
}

// ruleNeeds is one `ruleId: { needs }` entry of a group's table.
type ruleNeeds struct {
	ruleID string
	needs  string
}

// groupRules is one `group: { ruleId: { needs } }` entry of `groups`.
type groupRules struct {
	group string
	rules []ruleNeeds
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var movedRuleInfo = []ruleNeeds{
	{"drizzle-scope-unverified", "types"},
	{"pg-dynamic-query-text", "types"},
	{"prisma-scope-unverified", "types"},
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var phase5Rules = []ruleNeeds{
	{"express-cookie-auth-missing-csrf", "syntax"},
	{"graphql-batching-unbounded", "syntax"},
	{"jwt-weak-secret-literal", "syntax"},
	{"server-action-missing-auth", "syntax"},
	{"ssrf-redirect-bypass", "syntax"},
	{"vm-sandbox-escape", "syntax"},
}

var scopeRules = []ruleNeeds{
	{"knex-scope-unverified", "types"},
	{"kysely-scope-unverified", "types"},
	{"mikro-orm-scope-unverified", "types"},
	{"mongodb-scope-unverified", "types"},
	{"mongoose-scope-unverified", "types"},
	{"sequelize-scope-unverified", "types"},
	{"typeorm-scope-unverified", "types"},
}

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var impactEntries = []struct {
	ruleID string
	impact model.ImpactLevel
}{
	{"angular-bypass-security-trust", model.ImpactLevelHigh},
	{"auth-route-without-rate-limit", model.ImpactLevelMedium},
	{"azure-pipelines-script-injection", model.ImpactLevelHigh},
	{"bcrypt-low-cost", model.ImpactLevelMedium},
	{"bitbucket-pipelines-script-injection", model.ImpactLevelHigh},
	{"bitbucket-pipelines-unpinned-image", model.ImpactLevelLow},
	{"circleci-script-injection", model.ImpactLevelHigh},
	{"circleci-unpinned-image", model.ImpactLevelLow},
	{"circleci-unpinned-orb", model.ImpactLevelMedium},
	{"client-env-secret-exposed", model.ImpactLevelCritical},
	{"code-injection", model.ImpactLevelCritical},
	{"command-injection", model.ImpactLevelCritical},
	{"committed-secret", model.ImpactLevelCritical},
	{"compose-hardcoded-secret", model.ImpactLevelHigh},
	{"config-cors-credentials-any-origin", model.ImpactLevelMedium},
	{"config-unsafe-security-header", model.ImpactLevelLow},
	{"cookie-missing-security-flags", model.ImpactLevelHigh},
	{"cors-credentials-any-origin", model.ImpactLevelHigh},
	{"cors-origin-regex-unanchored", model.ImpactLevelMedium},
	{"csharp-binaryformatter-request-deserialization", model.ImpactLevelHigh},
	{"csharp-ef-from-sql-raw", model.ImpactLevelHigh},
	{"csharp-process-start", model.ImpactLevelMedium},
	{"database-error-in-response", model.ImpactLevelMedium},
	{"dependency-known-vulnerability", model.ImpactLevelMedium},
	{"discarded-signature-verification-result", model.ImpactLevelHigh},
	{"dockerfile-add-remote-url", model.ImpactLevelMedium},
	{"dockerfile-npm-install", model.ImpactLevelLow},
	{"dockerfile-runs-as-root", model.ImpactLevelMedium},
	{"dockerfile-secret-in-build", model.ImpactLevelHigh},
	{"dockerfile-unpinned-base-image", model.ImpactLevelLow},
	{"dom-xss-sink", model.ImpactLevelHigh},
	{"drizzle-scope-unverified", model.ImpactLevelHigh},
	{"drizzle-sql-raw-dynamic", model.ImpactLevelCritical},
	{"error-stack-in-response", model.ImpactLevelMedium},
	{"escape-replace-incomplete", model.ImpactLevelMedium},
	{"express-cookie-auth-missing-csrf", model.ImpactLevelHigh},
	{"express-missing-helmet", model.ImpactLevelLow},
	{"frontend-storage-secret-token", model.ImpactLevelMedium},
	{"github-actions-pull-request-target-checkout", model.ImpactLevelHigh},
	{"github-actions-script-injection", model.ImpactLevelHigh},
	{"github-actions-unpinned-action", model.ImpactLevelMedium},
	{"gitlab-ci-script-injection", model.ImpactLevelHigh},
	{"gitlab-ci-unpinned-image", model.ImpactLevelLow},
	{"gitlab-ci-unpinned-include", model.ImpactLevelMedium},
	{"go-exec-command-shell", model.ImpactLevelHigh},
	{"go-sql-sprintf-injection", model.ImpactLevelHigh},
	{"go-tls-insecure-skip-verify", model.ImpactLevelHigh},
	{"graphql-batching-unbounded", model.ImpactLevelMedium},
	{"graphql-introspection-enabled", model.ImpactLevelMedium},
	{"graphql-query-depth-unbounded", model.ImpactLevelMedium},
	{"hardcoded-secret", model.ImpactLevelCritical},
	{"hosting-redirect-external-wildcard", model.ImpactLevelMedium},
	{"insecure-cipher", model.ImpactLevelMedium},
	{"insecure-deserialization", model.ImpactLevelCritical},
	{"insecure-random-for-secret", model.ImpactLevelHigh},
	{"java-des-cipher", model.ImpactLevelMedium},
	{"java-objectinputstream-request-deserialization", model.ImpactLevelHigh},
	{"java-runtime-exec", model.ImpactLevelMedium},
	{"java-sql-string-concat", model.ImpactLevelHigh},
	{"jenkinsfile-credential-interpolation", model.ImpactLevelMedium},
	{"jenkinsfile-script-injection", model.ImpactLevelHigh},
	{"js-yaml-unsafe-schema", model.ImpactLevelHigh},
	{"jsx-javascript-url", model.ImpactLevelHigh},
	{"jwt-decode-for-auth", model.ImpactLevelHigh},
	{"jwt-none-algorithm", model.ImpactLevelCritical},
	{"jwt-sign-without-expiry", model.ImpactLevelMedium},
	{"jwt-verify-without-algorithms", model.ImpactLevelHigh},
	{"jwt-weak-secret-literal", model.ImpactLevelHigh},
	{"knex-raw-dynamic-text", model.ImpactLevelCritical},
	{"knex-scope-unverified", model.ImpactLevelHigh},
	{"kubernetes-privileged-container", model.ImpactLevelHigh},
	{"kysely-scope-unverified", model.ImpactLevelHigh},
	{"kysely-sql-raw-dynamic", model.ImpactLevelCritical},
	{"ldap-filter-injection", model.ImpactLevelHigh},
	{"mass-assignment", model.ImpactLevelHigh},
	{"mikro-orm-dynamic-query-text", model.ImpactLevelCritical},
	{"mikro-orm-scope-unverified", model.ImpactLevelHigh},
	{"mongodb-scope-unverified", model.ImpactLevelHigh},
	{"mongoose-scope-unverified", model.ImpactLevelHigh},
	{"mysql-dynamic-query-text", model.ImpactLevelCritical},
	{"mysql-object-placeholder-injection", model.ImpactLevelHigh},
	{"nest-validation-without-whitelist", model.ImpactLevelMedium},
	{"next-image-any-remote-host", model.ImpactLevelMedium},
	{"nginx-proxy-pass-request-host", model.ImpactLevelHigh},
	{"nosql-operator-injection", model.ImpactLevelHigh},
	{"open-redirect", model.ImpactLevelMedium},
	{"package-script-remote-code", model.ImpactLevelHigh},
	{"package-script-tls-verification-disabled", model.ImpactLevelMedium},
	{"password-hash-in-response", model.ImpactLevelHigh},
	{"path-traversal", model.ImpactLevelHigh},
	{"pg-dynamic-query-text", model.ImpactLevelMedium},
	{"plaintext-password-storage", model.ImpactLevelCritical},
	{"postmessage-missing-origin-check", model.ImpactLevelMedium},
	{"prisma-operator-injection", model.ImpactLevelHigh},
	{"prisma-raw-unsafe-dynamic", model.ImpactLevelCritical},
	{"prisma-scope-unverified", model.ImpactLevelHigh},
	{"prototype-pollution", model.ImpactLevelHigh},
	{"python-insecure-deserialization", model.ImpactLevelHigh},
	{"python-requests-tls-verify-disabled", model.ImpactLevelHigh},
	{"python-sqlite-unbound-value", model.ImpactLevelMedium},
	{"python-subprocess-shell-true", model.ImpactLevelHigh},
	{"python-unsafe-yaml-load", model.ImpactLevelHigh},
	{"raw-content-disposition-filename", model.ImpactLevelMedium},
	{"react-dangerously-set-inner-html", model.ImpactLevelHigh},
	{"reflected-xss-response", model.ImpactLevelLow},
	{"regex-catastrophic-backtracking", model.ImpactLevelHigh},
	{"regex-from-input", model.ImpactLevelMedium},
	{"request-selected-executable", model.ImpactLevelHigh},
	{"rust-command-shell", model.ImpactLevelHigh},
	{"rust-reqwest-danger-accept-invalid-certs", model.ImpactLevelHigh},
	{"rust-unsafe-raw-pointer-deref", model.ImpactLevelMedium},
	{"secret-compared-non-constant-time", model.ImpactLevelMedium},
	{"secret-in-log", model.ImpactLevelHigh},
	{"secret-in-url-query", model.ImpactLevelMedium},
	{"sequelize-dynamic-query-text", model.ImpactLevelCritical},
	{"sequelize-scope-unverified", model.ImpactLevelHigh},
	{"server-action-missing-auth", model.ImpactLevelHigh},
	{"sqlite-dynamic-query-text", model.ImpactLevelCritical},
	{"ssrf-redirect-bypass", model.ImpactLevelHigh},
	{"ssrf-request-url", model.ImpactLevelHigh},
	{"storage-object-public-acl", model.ImpactLevelHigh},
	{"template-autoescape-disabled", model.ImpactLevelMedium},
	{"template-injection", model.ImpactLevelCritical},
	{"template-javascript-url", model.ImpactLevelHigh},
	{"template-raw-html-binding", model.ImpactLevelMedium},
	{"terraform-admin-port-open-to-world", model.ImpactLevelHigh},
	{"terraform-database-publicly-accessible", model.ImpactLevelHigh},
	{"terraform-hardcoded-credential", model.ImpactLevelHigh},
	{"terraform-storage-bucket-public", model.ImpactLevelHigh},
	{"terraform-storage-encryption-disabled", model.ImpactLevelMedium},
	{"tls-verification-disabled", model.ImpactLevelHigh},
	{"trust-boundary-violation", model.ImpactLevelMedium},
	{"typeorm-dynamic-query-text", model.ImpactLevelCritical},
	{"typeorm-scope-unverified", model.ImpactLevelHigh},
	{"upload-client-filename", model.ImpactLevelMedium},
	{"vm-sandbox-escape", model.ImpactLevelCritical},
	{"vue-v-html-unsanitized", model.ImpactLevelHigh},
	{"weak-hash", model.ImpactLevelMedium},
	{"weak-password-hash", model.ImpactLevelHigh},
	{"web-server-directory-listing", model.ImpactLevelMedium},
	{"web-server-legacy-tls", model.ImpactLevelMedium},
	{"web-server-version-exposed", model.ImpactLevelLow},
	{"webhook-body-without-verification", model.ImpactLevelHigh},
	{"xml-external-entities", model.ImpactLevelMedium},
	{"xpath-injection", model.ImpactLevelHigh},
	{"zip-slip-extraction", model.ImpactLevelHigh},
}

// Rules the ast-grep polyglot scan reports from polyglot/security. They are syntactic patterns, so
// they are not in ruleInfo, which lists only the TypeScript source rules that --ignore accepts.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var polyglotRules = []string{
	"csharp-binaryformatter-request-deserialization",
	"csharp-ef-from-sql-raw",
	"csharp-process-start",
	"go-exec-command-shell",
	"go-sql-sprintf-injection",
	"go-tls-insecure-skip-verify",
	"java-des-cipher",
	"java-objectinputstream-request-deserialization",
	"java-runtime-exec",
	"java-sql-string-concat",
	"python-insecure-deserialization",
	"python-requests-tls-verify-disabled",
	"python-sqlite-unbound-value",
	"python-subprocess-shell-true",
	"python-unsafe-yaml-load",
	"rust-command-shell",
	"rust-reqwest-danger-accept-invalid-certs",
	"rust-unsafe-raw-pointer-deref",
}

var ruleIDNamespace = buildRuleIDs()

func buildRuleIDs() Namespace {
	groups := []groupRules{
		{"scope", scopeRules},
		{"injection", convertRuleNeeds(injection.Default, func(entry injection.RuleNeeds) ruleNeeds { return ruleNeeds{entry.RuleID, entry.Needs} })},
		{"request-forgery", convertRuleNeeds(secmisc.RuleIdsDefault2, func(entry secmisc.RuleNeeds) ruleNeeds { return ruleNeeds{entry.RuleID, entry.Needs} })},
		{"auth-crypto", convertRuleNeeds(requestforgeryupload.Default, func(entry requestforgeryupload.RuleIdNeeds) ruleNeeds { return ruleNeeds{entry.RuleId, entry.Needs} })},
		{"exposure", convertRuleNeeds(secexposure.Default, func(entry secexposure.RuleNeeds) ruleNeeds { return ruleNeeds{entry.RuleID, entry.Needs} })},
		{"deps", convertRuleNeeds(secmisc.Default, func(entry secmisc.RuleNeeds) ruleNeeds { return ruleNeeds{entry.RuleID, entry.Needs} })},
		{"files", convertRuleNeeds(secmisc.RuleIdsDefault, func(entry secmisc.RuleNeeds) ruleNeeds { return ruleNeeds{entry.RuleID, entry.Needs} })},
		{"phase5", phase5Rules},
	}

	ruleInfo := jskit.NewMap[string, RuleInfo]()
	movedRules := make([]string, 0, len(movedRuleInfo))
	for _, entry := range movedRuleInfo {
		ruleInfo.Set(entry.ruleID, RuleInfo{Group: "moved", Needs: entry.needs})
		movedRules = append(movedRules, entry.ruleID)
	}
	for _, group := range groups {
		for _, entry := range group.rules {
			if ruleInfo.Has(entry.ruleID) {
				panic("Duplicate security rule id: " + entry.ruleID)
			}
			ruleInfo.Set(entry.ruleID, RuleInfo{Group: group.group, Needs: entry.needs})
		}
	}

	impactByRule := jskit.NewMap[string, model.ImpactLevel]()
	for _, entry := range impactEntries {
		impactByRule.Set(entry.ruleID, entry.impact)
	}

	return Namespace{
		SecurityRules: ruleInfo.Keys(),
		PolyglotRules: polyglotRules,
		RuleInfo:      ruleInfo,
		ImpactByRule:  impactByRule,
		// Findings of these rules count for `--fail-on contract`. None yet; see the security design, open
		// question 1.
		ContractRules: jskit.NewSet[string](),
		MovedRules:    movedRules,
	}
}

func convertRuleNeeds[Entry any](entries []Entry, convert func(entry Entry) ruleNeeds) []ruleNeeds {
	converted := make([]ruleNeeds, len(entries))
	for index, entry := range entries {
		converted[index] = convert(entry)
	}
	return converted
}

// RuleIDs returns the namespace of the module.
func RuleIDs() Namespace {
	return ruleIDNamespace
}

// ImpactByRule is impactByRule: a function because Go has no constant map.
func ImpactByRule() *jskit.Map[string, model.ImpactLevel] {
	return ruleIDNamespace.ImpactByRule
}

// MovedRules is movedRules: a function because Go has no constant slice.
func MovedRules() []string {
	return ruleIDNamespace.MovedRules
}
