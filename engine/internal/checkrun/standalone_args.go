package checkrun

// The command line of a standalone checker: its options, the order it rejects them in and the words it does so with.

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	perfCommand  = "perf"
	relCommand   = "rel"
	secCommand   = "sec"
	a11yCommand  = "a11y"
	maintCommand = "maint"
)

func booleanOption(name string) lwconfig.Option {
	return lwconfig.Option{Name: name, Type: "boolean"}
}

func stringOption(name string) lwconfig.Option {
	return lwconfig.Option{Name: name, Type: "string"}
}

func listOption(name string) lwconfig.Option {
	return lwconfig.Option{Name: name, Type: "string", Multiple: true}
}

// standaloneOptionTable is sourceCheckOptions of cli-scan.ts, the options of security/cli.ts or those of
// maintainability/cli.ts.
func standaloneOptionTable(command string) []lwconfig.Option {
	options := []lwconfig.Option{{Name: "help", Type: "boolean", Short: "h"}}
	for _, name := range []string{"json", "include-contextual", "fix", "yes", "comments", "no-comments", "no-format", "staged"} {
		options = append(options, booleanOption(name))
	}
	for _, name := range []string{"format", "engine", "loadwise-config", "fail-on", "min-impact", "changed-since"} {
		options = append(options, stringOption(name))
	}
	for _, name := range []string{"workspace", "ignore", "only"} {
		options = append(options, listOption(name))
	}
	if command == maintCommand {
		return append(options, stringOption("config"), stringOption("graph"), stringOption("fix-selection"))
	}
	options = append(options, lwconfig.Option{Name: "project", Type: "string", Short: "p"}, stringOption("policy"),
		booleanOption("native"), booleanOption("online"),
		booleanOption("skip-hidden-rules"))
	if command != secCommand {
		options = append(options, stringOption("schema"), stringOption("with"), booleanOption("watch"))
	}
	return options
}

var (
	unknownLongOption = regexp.MustCompile(`^Unknown option '--([^'=]+)`)
	documentedOption  = regexp.MustCompile(`--[a-z][a-z0-9-]*`)
)

// unknownOptionError is the hint a command adds to parseArgs's unknown long option.
func unknownOptionError(command string, err error) error {
	failure, ok := err.(*lwconfig.Error)
	if !ok {
		return err
	}
	match := unknownLongOption.FindStringSubmatch(failure.Message)
	if match == nil {
		return err
	}
	var names []string
	for _, name := range documentedOption.FindAllString(standaloneUsage[command], -1) {
		if name = strings.TrimPrefix(name, "--"); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	message := "Unknown option --" + match[1] + "."
	if nearest, found := system.NearestMatch(match[1], names); found {
		message += " Did you mean --" + nearest + "?"
	}
	return lwconfig.NewUsageError(message + " Run loadwise " + command + " --help for the options.")
}

// standaloneArgs is a parsed and accepted standalone command line.
type standaloneArgs struct {
	command string
	*lwconfig.ParsedArgs
	baseline lwconfig.BaselineOptions
	// format is resolveFormat(values).
	format  string
	staged  bool
	changed bool
	// fixScan accepts --fix: the caller applies the edits.
	fixScan bool
}

func (args *standaloneArgs) value(name string) *string {
	if value, given := args.Strings[name]; given {
		return &value
	}
	return nil
}

func (args *standaloneArgs) text(name string) string { return args.Strings[name] }

func (args *standaloneArgs) baselineGiven() bool {
	return args.baseline.Baseline != nil || args.baseline.WriteBaseline != nil
}

var standaloneFormats = []string{"text", "json", "sarif", "github"}

// usage and plain are the two kinds of failure a command throws: with and without the crash-report hint.
func usage(message string) error { return lwconfig.NewUsageError(message) }
func plain(message string) error { return lwconfig.NewError(message) }

// parseStandalone reads the arguments after the command, in the order the command checks them. A --help command line
// is accepted as soon as it parses.
func parseStandalone(command string, argv []string, fixScan bool) (*standaloneArgs, error) {
	rest, baseline, err := lwconfig.ExtractBaselineFlags(argv)
	if err != nil {
		return nil, err
	}
	parsed, err := lwconfig.ParseArgs(rest, standaloneOptionTable(command))
	if err != nil {
		return nil, unknownOptionError(command, err)
	}
	args := &standaloneArgs{command: command, ParsedArgs: parsed, baseline: baseline,
		staged: parsed.Booleans["staged"], fixScan: fixScan}
	_, since := parsed.Strings["changed-since"]
	args.changed = args.staged || since
	if parsed.Booleans["help"] {
		return args, nil
	}
	switch command {
	case maintCommand:
		return args, args.checkMaint()
	case secCommand:
		return args, args.checkSecurity()
	}
	return args, args.checkSource()
}

// onlyIds are the finding ids of the --only lists.
func (args *standaloneArgs) onlyIds() []string {
	var ids []string
	for _, list := range args.Multiples["only"] {
		for _, id := range strings.Split(list, ",") {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (args *standaloneArgs) checkOnly(fail func(string) error) error {
	switch {
	case len(args.Multiples["only"]) > 0 && !args.Booleans["fix"]:
		return fail("--only is only valid with --fix.")
	case len(args.Multiples["only"]) > 0 && len(args.onlyIds()) == 0:
		return fail("--only needs at least one finding id.")
	}
	return nil
}

func (args *standaloneArgs) checkFixOptions(fail func(string) error) error {
	switch {
	case args.Booleans["yes"] && !args.Booleans["fix"]:
		return fail("--yes is only valid with --fix.")
	case (args.Booleans["comments"] || args.Booleans["no-comments"] || args.Booleans["no-format"]) && !args.Booleans["fix"]:
		return fail("--comments, --no-comments and --no-format are only valid with --fix.")
	}
	return nil
}

// checkFixFormat refuses the reports --fix cannot print.
func (args *standaloneArgs) checkFixFormat(fail func(string) error) error {
	structured := args.format == "sarif" || args.format == "github"
	source := args.command == perfCommand || args.command == relCommand || args.command == a11yCommand
	switch {
	case source && structured && (args.Booleans["fix"] || args.Booleans["watch"]):
		return fail("--format sarif and github cannot be combined with --watch or --fix.")
	case args.Booleans["fix"] && structured:
		return fail("--format sarif and github cannot be combined with --fix.")
	case args.Booleans["fix"] && args.format == "json" && len(args.onlyIds()) == 0:
		return fail("--fix prints a report with --json only with --only.")
	}
	return nil
}

// resolveFormat is resolveFormat of lib/shared/reporting/formats.ts.
func (args *standaloneArgs) resolveFormat() error {
	format, given := args.Strings["format"]
	switch {
	case given && !slices.Contains(standaloneFormats, format):
		return plain("--format must be " + strings.Join(standaloneFormats, ", ") + ".")
	case given && args.Booleans["json"] && format != "json":
		return plain("--json cannot be combined with --format " + format + ".")
	case given:
		args.format = format
	case args.Booleans["json"]:
		args.format = "json"
	default:
		args.format = "text"
	}
	return nil
}

func (args *standaloneArgs) checkMinImpact() error {
	levels := []string{"low", "medium", "high", "critical"}
	if level, given := args.Strings["min-impact"]; given && !slices.Contains(levels, level) {
		return plain("--min-impact must be one of " + strings.Join(levels, ", ") + ".")
	}
	return nil
}

func (args *standaloneArgs) failOnAccepted() bool {
	value, given := args.Strings["fail-on"]
	return !given || value == "all" || value == "contract"
}

// checkEngine refuses the engines of the TypeScript CLI, and hands over the runs that need one of them or a mode
// this port does not have.
func (args *standaloneArgs) checkEngine() error {
	engine, given := args.Strings["engine"]
	switch {
	case args.Booleans["native"] || given && (engine == "native" || engine == "js"):
		return unsupported("an engine of the TypeScript CLI")
	case given && engine != "auto" && engine != "go":
		return usage("--engine must be auto, native, js or go.")
	}
	return nil
}

func (args *standaloneArgs) checkNamedProject() error {
	if _, given := args.Strings["project"]; given && len(args.Positionals) > 0 {
		return usage("Choose either a project or explicit source files.")
	}
	return nil
}

func (args *standaloneArgs) handOver() error {
	switch {
	case args.Booleans["fix"] && !args.fixScan:
		return unsupported("--fix")
	case args.Booleans["watch"]:
		return unsupported("--watch")
	case args.Booleans["skip-hidden-rules"] || args.value("with") != nil:
		return unsupported("an option only other commands pass")
	}
	return nil
}

const (
	stagedAndSince      = "Choose either --staged or --changed-since."
	writeBaselineScoped = "--write-baseline records every finding; it cannot be combined with --staged or --changed-since."
	baselineWithFix     = "--baseline and --write-baseline cannot be combined with --fix or --watch."
)

func (args *standaloneArgs) stagedSince() bool {
	return args.staged && args.value("changed-since") != nil
}

// checkSource is validateSourceOptions of cli-scan.ts and readChangedScope of cli-output.ts up to the git reads.
func (args *standaloneArgs) checkSource() error {
	if err := args.checkNamedProject(); err != nil {
		return err
	}
	if !args.failOnAccepted() {
		return usage("--fail-on must be all or contract.")
	}
	if err := args.checkEngine(); err != nil {
		return err
	}
	if err := args.checkOnly(usage); err != nil {
		return err
	}
	fixOrWatch := args.Booleans["fix"] || args.Booleans["watch"]
	switch {
	case args.Booleans["fix"] && args.Booleans["watch"]:
		return usage("--fix cannot be combined with --watch.")
	case args.baselineGiven() && fixOrWatch:
		return usage(baselineWithFix)
	case args.baseline.WriteBaseline != nil && args.changed:
		return usage(writeBaselineScoped)
	}
	if err := args.checkFixOptions(usage); err != nil {
		return err
	}
	if err := args.resolveFormat(); err != nil {
		return err
	}
	if err := args.checkFixFormat(usage); err != nil {
		return err
	}
	if args.Booleans["online"] && args.command != secCommand {
		return usage("--online needs the security checker.")
	}
	if err := args.checkMinImpact(); err != nil {
		return err
	}
	switch {
	case args.stagedSince():
		return usage(stagedAndSince)
	case args.changed && (len(args.Positionals) > 0 || fixOrWatch):
		return usage("--staged and --changed-since cannot be combined with explicit files, --watch or --fix.")
	}
	return args.handOver()
}

// checkSecurity is parseSecurityArgs of security/cli.ts and what main checks before it scans.
func (args *standaloneArgs) checkSecurity() error {
	if err := args.checkNamedProject(); err != nil {
		return err
	}
	if !args.failOnAccepted() {
		return plain("--fail-on must be all or contract.")
	}
	for _, check := range []func() error{args.checkEngine, func() error { return args.checkOnly(plain) },
		args.resolveFormat, args.checkMinImpact, func() error { return args.checkFixFormat(plain) },
		func() error { return args.checkFixOptions(plain) }} {
		if err := check(); err != nil {
			return err
		}
	}
	switch {
	case args.baselineGiven() && args.Booleans["fix"]:
		return plain("--baseline and --write-baseline cannot be combined with --fix.")
	case args.stagedSince():
		return plain(stagedAndSince)
	case args.changed && (len(args.Positionals) > 0 || args.Booleans["fix"]):
		return plain("--staged and --changed-since cannot be combined with explicit files or --fix.")
	}
	return args.handOver()
}

// checkMaint is parseScanOptions of maintainability/cli.ts.
func (args *standaloneArgs) checkMaint() error {
	engine, given := args.Strings["engine"]
	switch {
	case given && engine == "js":
		return unsupported("an engine of the TypeScript CLI")
	case given && engine != "auto" && engine != "go":
		return plain("--engine must be auto, js or go.")
	case len(args.Positionals) > 1 || !args.failOnAccepted():
		return plain("Pass one directory and --fail-on contract or all.")
	}
	if err := args.checkMinImpact(); err != nil {
		return err
	}
	if err := args.resolveFormat(); err != nil {
		return err
	}
	fix := args.Booleans["fix"]
	if fix && (args.format == "sarif" || args.format == "github") {
		return plain("--format sarif and github cannot be combined with --fix.")
	}
	if err := args.checkOnly(plain); err != nil {
		return err
	}
	if fix && (args.value("graph") != nil || args.format == "json" && len(args.Multiples["only"]) == 0) {
		return plain("--fix cannot be combined with --graph, or with --json unless --only is given.")
	}
	if args.Booleans["yes"] && !fix {
		return plain("--yes is only valid with --fix.")
	}
	if args.value("fix-selection") != nil && (fix || args.format != "json") {
		return plain("--fix-selection is only valid with --json and without --fix.")
	}
	if err := args.checkFixOptions(plain); err != nil {
		return err
	}
	switch {
	case args.baselineGiven() && fix:
		return plain("--baseline and --write-baseline cannot be combined with --fix.")
	case args.baseline.WriteBaseline != nil && args.changed:
		return plain(writeBaselineScoped)
	case fix && !args.fixScan:
		return unsupported("--fix")
	case args.value("fix-selection") != nil:
		return unsupported("--fix-selection")
	}
	return nil
}
