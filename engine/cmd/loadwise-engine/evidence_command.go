package main

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const (
	evidencePlanUsage   = "Usage: loadwise perf plan <explain.json> [--json]\nInspect an executed query plan.\n"
	evidenceTracesUsage = "Usage: loadwise perf traces <trace.json> [--threshold <count>] [--json]\n" +
		"Find repeated sibling database calls in an OTLP, Jaeger, or Zipkin JSON trace. The default threshold is 5.\n"
	defaultTraceThreshold = 5
	safeIntegerBits       = 53
)

func runEvidence(operation string, args []string) {
	runWhole([]string{"perf", operation}, args, func() commandResult {
		return evidenceCommand(operation, args)
	})
}

func evidenceCommand(operation string, typed []string) commandResult {
	args, err := lwconfig.Preprocess(typed, os.Getenv)
	if err != nil {
		return standaloneFailure(err)
	}
	options := []lwconfig.Option{{Name: "help", Type: "boolean", Short: "h"}, {Name: "json", Type: "boolean"}}
	usage, label, missing := evidencePlanUsage, "Plan", "Pass exactly one executed query plan to plan."
	if operation == "traces" {
		options = append(options, lwconfig.Option{Name: "threshold", Type: "string"})
		usage, label, missing = evidenceTracesUsage, "Trace", "Pass exactly one JSON trace export to traces."
	}
	values, err := lwconfig.ParseArgs(args, options)
	if err != nil {
		if slices.Contains(typed, "--all-findings") {
			err = lwconfig.RenameUnknownOption(err, "--include-contextual", "--all-findings")
		}
		return standaloneFailure(lwconfig.NameUnknownOption(err, "perf "+operation, usage))
	}
	if values.Booleans["help"] {
		return commandResult{Stdout: usage}
	}
	if len(values.Positionals) != 1 {
		return standaloneFailure(&lwconfig.Error{Message: missing, Usage: true})
	}
	threshold := defaultTraceThreshold
	if value, given := values.Strings["threshold"]; given {
		count, err := strconv.ParseUint(value, 10, safeIntegerBits)
		if err != nil || count < 2 {
			return standaloneFailure(&lwconfig.Error{Message: "--threshold must be an integer of at least 2.", Usage: true})
		}
		threshold = int(count)
	}
	input, err := readEvidence(values.Positionals[0], label)
	if err != nil {
		return standaloneFailure(err)
	}
	return reportEvidence(operation, input, threshold, values.Booleans["json"])
}

func reportEvidence(operation string, input []byte, threshold int, asJSON bool) commandResult {
	report := jsv.NewObject()
	var findings []*rule.Finding
	var summary string
	if operation == "plan" {
		plan, err := inspectEvidencePlan(input)
		if err != nil {
			return standaloneFailure(err)
		}
		report.Set("engine", plan.Engine)
		findings = plan.Findings
		summary = fmt.Sprintf("%s execution plan, %d finding(s).\n", plan.Engine, len(findings))
	} else {
		trace, err := inspectEvidenceTraces(input, threshold)
		if err != nil {
			return standaloneFailure(err)
		}
		report.Set("scannedSpans", trace.ScannedSpans)
		report.Set("eligibleDbSpans", trace.EligibleDbSpans)
		findings = trace.Findings
		summary = fmt.Sprintf("%d distinct eligible DB span(s) across %d input span(s), %d finding(s).\n",
			trace.EligibleDbSpans, trace.ScannedSpans, len(findings))
	}
	var result commandResult
	if len(findings) != 0 {
		result.Code = 1
	}
	var output strings.Builder
	var entries []any
	if asJSON {
		entries = make([]any, len(findings))
	}
	for index, finding := range findings {
		entry, err := finish.FromRule(finding)
		if err != nil {
			return standaloneFailure(err)
		}
		if asJSON {
			entries[index] = entry
		} else if operation == "plan" {
			fmt.Fprintf(&output, "%s [%s] %s ", entry.Str("path"), entry.Str("ruleId"), entry.Str("message"))
			entry.Delete("path")
			entry.Delete("ruleId")
			entry.Delete("message")
			output.WriteString(jsv.MustStringify(entry, 0) + "\n")
		} else {
			writeTraceFinding(&output, entry)
		}
	}
	if asJSON {
		report.Set("findings", entries)
		result.Stdout = jsv.MustStringify(report, 2) + "\n"
	} else {
		output.WriteString(summary)
		result.Stdout = output.String()
	}
	return result
}

func writeTraceFinding(output *strings.Builder, entry *jsv.Object) {
	parent := entry.Str("parentSpanId")
	if parent == "" {
		parent = "(root)"
	}
	fmt.Fprintf(output, "%s parent %s [%s] %s\n", entry.Str("traceId"), parent, entry.Str("ruleId"), entry.Str("message"))
	if impact := text.FormatImpact(entry.Get("impact")); impact != "" {
		output.WriteString("  " + impact + "\n")
	}
}
