package corejsonworking

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// configuredPoolTimeout is `policy?.ruleOptions?.('pool-without-connection-timeout', policyFile)?.connectionTimeoutMillis`
// of analyzeFile: nil unless the option is there, and a number only when it is one.
func configuredPoolTimeout(context *rule.Context, file string) any {
	policyFile := file
	if directory := context.Scan.Policy.ProjectDirectory(); directory != "" {
		policyFile = rule.RelativePosix(directory, context.FileName())
	}
	raw, found := context.Scan.Policy.RuleOptions("pool-without-connection-timeout", policyFile)["connectionTimeoutMillis"]
	if !found {
		return nil
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func emitAll(context *rule.Context, findings []*rule.Finding) {
	for _, finding := range findings {
		context.Emit(finding)
	}
}

func init() {
	rule.Register(rule.Entry{
		Hook: rel.HookFile, Name: "pool-timeout#checkPoolTimeout", Unit: unitID,
		Rules: []string{"pool-without-connection-timeout"},
		File: func(context *rule.Context) {
			file := rel.RelativeFile(context)
			emitAll(context, CheckPoolTimeout(context, file, configuredPoolTimeout(context, file)))
		},
	}, rule.Entry{
		Hook: rel.HookFile, Name: "parse-failure-reset#checkParseFailureReset", Unit: unitID,
		Rules: []string{"parse-failure-resets-file"},
		File: func(context *rule.Context) {
			emitAll(context, CheckParseFailureReset(context, rel.RelativeFile(context)))
		},
	}, rule.Entry{
		Hook: rel.HookFile, Name: "lossy-text-rewrite#checkLossyTextRewrite", Unit: unitID,
		Rules: []string{"lossy-same-file-text-rewrite"},
		File: func(context *rule.Context) {
			emitAll(context, CheckLossyTextRewrite(context, rel.RelativeFile(context)))
		},
	}, rule.Entry{
		Hook: rel.HookFile, Name: "promise-usage#checkPromiseUsage", Unit: unitID,
		Rules: []string{"async-array-predicate", "async-promise-executor"},
		Direct: func(context *rule.Context, arguments map[string]json.RawMessage) {
			var strictNullChecks bool
			_ = json.Unmarshal(arguments["strictNullChecks"], &strictNullChecks)
			emitAll(context, CheckPromiseUsage(context, rel.RelativeFile(context), strictNullChecks))
		},
		File: func(context *rule.Context) {
			emitAll(context, CheckPromiseUsage(context, rel.RelativeFile(context), context.StrictNullChecks()))
		},
	})
}
