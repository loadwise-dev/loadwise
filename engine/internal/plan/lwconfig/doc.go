// Package lwconfig loads and validates loadwise.config.json and derives what `loadwise check` sends to the engine, as
// the Node CLI does. It mirrors:
//
//   - lib/shared/config.ts: loadConfig (extends chains, JSONC, rule packs), loadSettings, loadSourceSettings and
//     createSettings (rule layers, overrides, ignore, isRuleEnabled, ruleOptions, policy sections);
//   - lib/shared/config-rule-validation.ts, lib/shared/declarative-rule-packs.ts: config and rule-pack validation;
//   - lib/shared/review-first-rules.ts, lib/shared/reporting/skipped-rules.ts, lib/shared/rule-registry.ts: the rules
//     a default report hides and request.skipRules (tables in registry.json, see gen_registry.mjs);
//   - lib/shared/check-args.ts, lib/shared/check-options.ts, lib/shared/cli-dispatch.ts, bin/loadwise.ts: the check
//     command line, its checker selection and its error messages;
//   - lib/shared/check.ts: skipsHiddenRules, sharedArgs and ignoreArgs;
//   - lib/performance/cli/cli-scan.ts, lib/performance/parallel/worker-policy.ts,
//     lib/performance/engine/go-engine.ts, lib/performance/query-loops/query-policy.ts: request.policy;
//   - lib/maintainability/project.ts, lib/maintainability/quality/limits.ts, lib/maintainability/engine-scan.ts: the
//     maintainability request's policy and options.
//
// Errors are *Error values carrying the Node message; ExitCode and Stderr give what the CLI exits with and prints.
package lwconfig
