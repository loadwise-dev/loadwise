// Package lwconfig loads and validates loadwise.config.json and derives what `loadwise check` sends to the engine. It
// covers:
//
//   - loading the config (extends chains, JSONC, rule packs) and building settings (rule layers, overrides, ignore,
//     enabled rules, rule options, policy sections);
//   - config and rule-pack validation;
//   - the rules a default report hides and request.skipRules (tables in registry.json, see gen_registry.mjs);
//   - the check command line, its checker selection and its error messages;
//   - which hidden rules are skipped and which arguments and ignores the checkers share;
//   - request.policy of the source checkers;
//   - the maintainability request's policy and options.
//
// Errors are *Error values carrying the message the CLI prints; ExitCode and Stderr give what it exits with and
// prints.
package lwconfig
