package polyglotcli

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// The pillars of the three commands, as finish names them.
const (
	Performance = "performance"
	Reliability = "reliability"
	Security    = "security"
)

const securityUsage = `Usage:
  loadwise sec polyglot <paths...> [--format text|json|sarif|github] [--json] [--min-impact low|medium|high|critical] [--all-findings] [--loadwise-config <file>]

Checks non-JavaScript sources (Python, Go, Java, C#, Rust).
Exit codes: 0 passed, 1 findings, 2 invalid input or configuration.
`

func scanUsage(checker string) string {
	return "Usage: loadwise " + checker + " polyglot <paths...> [--json] [--all-findings] [--min-impact <level>] " +
		"[--loadwise-config <file>]\nCheck non-JavaScript files or directories. Requires the optional ast-grep binary.\n"
}

var scanOptions = []lwconfig.Option{
	{Name: "help", Type: "boolean", Short: "h"},
	{Name: "json", Type: "boolean"},
	{Name: "min-impact", Type: "string"},
	{Name: "loadwise-config", Type: "string"},
	{Name: "include-contextual", Type: "boolean"},
}

var securityOptions = append(slices.Clone(scanOptions), lwconfig.Option{Name: "format", Type: "string"})

var impactLevels = []string{"low", "medium", "high", "critical"}

const (
	javaDesRule             = "java-des-cipher"
	javaDesModeEvidenceRule = "java-des-cipher-mode-evidence"
)

// Invocation is one `loadwise <perf|rel|sec> polyglot` command line.
type Invocation struct {
	// Pillar is Performance, Reliability or Security.
	Pillar      string
	Args        []string
	Cwd         string
	PackageRoot string
	Getenv      func(string) string
	StdoutTTY   bool
}

// Output is what the command prints and exits with.
type Output struct {
	Stdout string
	Stderr string
	Code   int
	// Threw marks a failure bin/loadwise.ts catches, after which it asks for no agent review.
	Threw bool
	// Announcement is printed after everything else, as the process ends.
	Announcement string
}

type command struct {
	Invocation
	stderr   strings.Builder
	announce func() string
}

func (c *command) note(line string) { c.stderr.WriteString(line + "\n") }

// Execute runs one command.
func Execute(invocation Invocation) Output {
	c := &command{Invocation: invocation}
	output, err := c.run()
	if err != nil {
		failure, known := errors.AsType[*lwconfig.Error](err)
		if !known {
			failure = &lwconfig.Error{Message: err.Error()}
		}
		output = Output{Stderr: failure.Stderr(), Code: lwconfig.InvalidInputCode, Threw: true}
	}
	output.Stderr = c.stderr.String() + output.Stderr
	if c.announce != nil {
		output.Announcement = c.announce()
	}
	return output
}

type values struct {
	paths             []string
	json              bool
	format            string
	minImpact         string
	includeContextual bool
	config            *string
}

// parse reads the command line; help is the text to print in place of a scan, "" for a scan.
func (c *command) parse() (values, string, error) {
	checker, options, usage := "perf", scanOptions, scanUsage("perf")
	switch c.Pillar {
	case Reliability:
		checker, usage = "rel", scanUsage("rel")
	case Security:
		checker, options, usage = "sec", securityOptions, securityUsage
	}
	args, err := lwconfig.Preprocess(c.Args, c.Getenv)
	if err != nil {
		return values{}, "", err
	}
	parsed, err := lwconfig.ParseArgs(args, options)
	if err != nil {
		// Only a long option is renamed; a short one keeps the parser's own words.
		if strings.HasPrefix(err.Error(), "Unknown option '--") {
			err = lwconfig.NameUnknownOption(err, checker+" polyglot", usage)
		}
		return values{}, "", err
	}
	if parsed.Booleans["help"] {
		return values{}, usage, nil
	}
	read := values{paths: parsed.Positionals, json: parsed.Booleans["json"],
		includeContextual: parsed.Booleans["include-contextual"]}
	if c.Pillar == Security {
		format, given := parsed.Strings["format"]
		if given && format == "" {
			return values{}, "", errors.New("--format must be text, json, sarif, github.")
		}
		if read.format, err = formats.ResolveFormat(format, read.json, false); err != nil {
			return values{}, "", err
		}
	}
	minImpact, given := parsed.Strings["min-impact"]
	if given && !slices.Contains(impactLevels, minImpact) {
		return values{}, "", errors.New("--min-impact must be one of " + strings.Join(impactLevels, ", ") + ".")
	}
	read.minImpact = minImpact
	if len(read.paths) == 0 {
		message := "Pass at least one file or directory to polyglot."
		if c.Pillar == Security {
			return values{}, "", errors.New(message)
		}
		return values{}, "", lwconfig.NewUsageError(message)
	}
	if config, named := parsed.Strings["loadwise-config"]; named {
		read.config = &config
	}
	return read, "", nil
}

func (c *command) run() (Output, error) {
	read, help, err := c.parse()
	if err != nil || help != "" {
		return Output{Stdout: help}, err
	}
	settings, err := lwconfig.LoadWith(lwconfig.LoadOptions{Directory: c.Cwd, Explicit: read.config, Cwd: c.Cwd,
		Getenv: c.Getenv})
	if err != nil {
		return Output{}, err
	}
	for _, note := range settings.Notes {
		c.note(note)
	}
	env, announce := checkrun.CommandEnv(c.Cwd, c.Getenv)
	c.announce = announce
	scan, err := c.scan(env, settings, read)
	if err != nil {
		return Output{}, err
	}
	return c.report(env, settings, read, scan), nil
}

func (c *command) scan(env *finish.Env, settings *lwconfig.Settings, read values) (Scan, error) {
	packageRoot := env.Resolve(c.PackageRoot)
	request := ScanRequest{
		Env:         env,
		PackageRoot: packageRoot,
		Config:      filepath.Join(packageRoot, "polyglot", c.Pillar, "sgconfig.yml"),
		Paths:       read.paths,
		Note:        c.note,
	}
	if settings.HasIgnore() {
		request.IsIgnored = func(file string, subtree bool) bool { return settings.IsIgnored(c.Cwd, file, subtree) }
	}
	switch c.Pillar {
	case Performance:
		request.Extensions = performanceExtensions
	case Reliability:
		request.Extensions = reliabilityExtensions
		for _, ruleID := range requestBudgetRules {
			if !read.includeContextual || !settings.MayEnableRule(ruleID) {
				request.DisabledRules = append(request.DisabledRules, ruleID)
			}
		}
	case Security:
		if settings.IsRuleOffEverywhere(javaDesRule) {
			request.DisabledRules = []string{javaDesRule, javaDesModeEvidenceRule}
			break
		}
		scan, err := Run(context.Background(), request)
		if err != nil {
			return Scan{}, err
		}
		scan.Findings = readDesModes(scan.Findings)
		return scan, nil
	}
	return Run(context.Background(), request)
}

// readDesModes words each DES finding by the operation mode its evidence rule saw.
func readDesModes(findings []Finding) []Finding {
	type position struct {
		file         string
		line, column int
	}
	modes := map[position]string{}
	for _, finding := range findings {
		if finding.RuleID == javaDesModeEvidenceRule {
			modes[position{finding.File, finding.Line, finding.Column}] = finding.Message
		}
	}
	findings = slices.DeleteFunc(findings, func(finding Finding) bool { return finding.RuleID == javaDesModeEvidenceRule })
	for index, finding := range findings {
		if finding.RuleID != javaDesRule {
			continue
		}
		switch modes[position{finding.File, finding.Line, finding.Column}] {
		case "ENCRYPT_MODE":
			findings[index].Message = "A JCA DES cipher is initialized for encryption. Review a migration to authenticated encryption."
		case "DECRYPT_MODE":
			findings[index].ContextualReason = "The next statement initializes this cipher for decryption. It may be required for legacy migration."
		default:
			findings[index].Message = "JCA explicitly selects DES. The operation mode is not visible here. Verify how the cipher is used."
		}
	}
	return findings
}

// reportObject orders the keys as the report did: `sec` names its findings before the skipped files, and no skipped
// files at all.
func reportObject(scan Scan, security bool) *jsv.Object {
	report := jsv.NewObject()
	report.Set("scannedFiles", float64(scan.ScannedFiles))
	if security {
		report.Set("findings", []any{})
	}
	if len(scan.SkippedFiles) > 0 {
		skipped := make([]any, len(scan.SkippedFiles))
		for index, file := range scan.SkippedFiles {
			skipped[index] = jsv.NewObject(jsv.Member{Key: "file", Value: file.File}, jsv.Member{Key: "reason", Value: file.Reason})
		}
		report.Set("skippedFiles", skipped)
	} else if !security {
		report.Set("skippedFiles", float64(0))
	}
	findings := make([]any, len(scan.Findings))
	for index, finding := range scan.Findings {
		object := jsv.NewObject(
			jsv.Member{Key: "file", Value: finding.File},
			jsv.Member{Key: "line", Value: float64(finding.Line)},
			jsv.Member{Key: "column", Value: float64(finding.Column)},
			jsv.Member{Key: "ruleId", Value: finding.RuleID},
			jsv.Member{Key: "message", Value: finding.Message},
		)
		if finding.ContextualReason != "" {
			object.Set("contextualReason", finding.ContextualReason)
		}
		findings[index] = object
	}
	report.Set("findings", findings)
	return report
}

func (c *command) report(env *finish.Env, settings *lwconfig.Settings, read values, scan Scan) Output {
	format := read.format
	if c.Pillar != Security {
		format = "text"
		if read.json {
			format = "json"
		} else {
			for _, file := range scan.SkippedFiles {
				c.note(system.TerminalSafe("Note: " + file.File + " was skipped (" + file.Reason + ")."))
			}
		}
	}
	run := finish.SourceRun{
		Pillar:            c.Pillar,
		Result:            reportObject(scan, c.Pillar == Security),
		Settings:          finish.NewSettings(env, checkrun.StandaloneSettings(settings)),
		IncludeContextual: &read.includeContextual,
		MinImpact:         read.minImpact,
		Output: text.SourceOptions{
			Format:              format,
			IncludeContextual:   read.includeContextual,
			Pillar:              c.Pillar,
			Root:                c.Cwd,
			RepositoryDirectory: c.Cwd,
			Render:              checkrun.Renderer(c.Cwd),
		},
	}
	var outcome finish.Outcome
	if c.Pillar == Security {
		outcome = env.FinishSecurity(run)
	} else {
		outcome = env.FinishSourcePillar(run)
	}
	stdout := outcome.Stdout
	if format == "text" {
		stdout = text.StyleTerminalText(stdout, checkrun.SupportsColor(c.StdoutTTY))
	}
	if c.Pillar != Security {
		input := c.Cwd
		if len(read.paths) == 1 {
			input = env.Resolve(read.paths[0])
		}
		checkrun.NotifyEditor(c.Cwd, input, c.Getenv)
	}
	code := outcome.Code
	if len(scan.SkippedFiles) > 0 {
		code = lwconfig.InvalidInputCode
	}
	return Output{Stdout: stdout, Stderr: outcome.Stderr, Code: code}
}
