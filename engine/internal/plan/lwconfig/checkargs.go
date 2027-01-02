package lwconfig

import (
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// CheckValues are the parsed `loadwise check` options (checkOptions of lib/shared/check-options.ts). A string option
// is nil when absent.
type CheckValues struct {
	Help, JSON, Confidence, Review, Watch, Online, IncludeContextual, Staged, Uncommitted bool
	ReportUnusedDismissals, ReportCrashes, Verbose, Open                                  bool
	Format, ChangedSince, FailOn, MinImpact, Only, Skip, Config                           *string
	Ignore, Workspace                                                                     []string
}

// BaselineFlag is one of --baseline and --write-baseline; File is nil when the flag names no file.
type BaselineFlag struct {
	File *string
}

// BaselineOptions are the baseline flags extractBaselineFlags takes out of the arguments; nil when absent.
type BaselineOptions struct {
	Baseline, WriteBaseline *BaselineFlag
}

// CheckOptions is what parseCheckArgs of lib/shared/check-args.ts returns.
type CheckOptions struct {
	Values    CheckValues
	Format    string
	Directory string
	// Selected are the checker names to run (perf, rel, maint, sec, a11y), in report order.
	Selected []string
	Settings *Settings
	Baseline BaselineOptions
	// Notes are the stderr lines parsing printed, in order.
	Notes []string
	// Cwd is the working directory relative paths resolve from.
	Cwd string
	// IsChangedFile is isChangedFile of the changed-line scope; nil for a full check.
	IsChangedFile func(file string) bool
	// ChangedMaintFiles are the files maintainability's changed-line run names, project-relative; nil for a full
	// check, empty when there is nothing to scan.
	ChangedMaintFiles []string
	// FixSelection is the internal --fix-selection, "all" or finding ids; nil for an ordinary check.
	FixSelection *string
	// Runs is the internal --runs, the scan `loadwise fix` reads.
	Runs bool
	// Standalone is set for a standalone checker run, nil for a check.
	Standalone *StandaloneOptions
}

// recognizedCommands is recognizedCommands of lib/shared/check-options.ts.
var recognizedCommands = []string{"check", "perf", "rel", "maint", "sec", "a11y", "fix", "explain", "report-fp",
	"baseline", "lsp", "editor", "agent", "completion", "--version", "-v", "--help", "-h"}

var checkFormats = []string{"text", "json", "sarif", "github", "gitlab", "junit", "checkstyle", "markdown", "html", "compact", "grouped", "editor"}

var impactLevels = []string{"low", "medium", "high", "critical"}

var concurrencyValue = regexp.MustCompile(`^[1-9]\d*$`)

// ErrNotCheck is returned by ParseCommandLine for a command line that runs another command than check.
var ErrNotCheck = errors.New("lwconfig: not a check command line")

// ParseCommandLine handles a `loadwise` command line (process.argv without node and the script) before and around
// parseCheckArgs: --concurrency, --all-findings, a leading --report-crashes, the optional "check" command and the
// unknown-option messages. --help and --version as the first argument, and other commands, return ErrNotCheck.
func ParseCommandLine(argv []string, cwd string, getenv func(string) string) (*CheckOptions, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	args, err := Preprocess(argv, getenv)
	if err != nil {
		return nil, err
	}
	if len(args) > 0 && args[0] != "check" && slices.Contains(recognizedCommands, args[0]) {
		return nil, ErrNotCheck
	}
	if len(args) > 0 {
		if err := rejectMissingFirstArgument(args[0], cwd); err != nil {
			return nil, err
		}
		if args[0] == "check" {
			args = args[1:]
		}
	}
	return explainCheckOptionError(ParseCheckArgs(args, cwd, getenv))
}

func validConcurrency(value string) bool {
	return value == "" || value == "off" || value == "auto" || concurrencyValue.MatchString(value)
}

func takeConcurrencyOption(given []string) (kept []string, value string, found bool) {
	end := slices.Index(given, "--")
	for index := 0; index < len(given); index++ {
		option := given[index]
		isOption := end == -1 || index < end
		switch {
		case isOption && option == "--concurrency":
			value, found = "missing", true
			if index+1 < len(given) {
				index++
				value = given[index]
			}
		case isOption && strings.HasPrefix(option, "--concurrency="):
			value, found = option[len("--concurrency="):], true
		default:
			kept = append(kept, option)
		}
	}
	return kept, value, found
}

func renameAllFindingsOption(given []string) []string {
	end := slices.Index(given, "--")
	renamed := slices.Clone(given)
	for index, option := range renamed {
		if option == "--all-findings" && (end == -1 || index < end) {
			renamed[index] = "--include-contextual"
		}
	}
	return renamed
}

func rejectMissingFirstArgument(argument, cwd string) error {
	if argument == "" || strings.HasPrefix(argument, "-") || slices.Contains(recognizedCommands, argument) {
		return nil
	}
	if _, err := observed.Stat(resolvePath(cwd, argument)); err == nil {
		return nil
	}
	var names []string
	for _, name := range recognizedCommands {
		if !strings.HasPrefix(name, "-") {
			names = append(names, name)
		}
	}
	if !strings.ContainsAny(argument, `\/`) {
		if suggestion, found := system.NearestMatch(argument, names); found {
			return usageError("No such project directory: " + argument + ". Did you mean the \"" + suggestion + "\" command?")
		}
	}
	return usageError("No such project directory: " + argument)
}

var unknownLongOption = regexp.MustCompile(`^Unknown option '--([^'=]+)`)

func explainCheckOptionError(options *CheckOptions, err error) (*CheckOptions, error) {
	if err == nil {
		return options, nil
	}
	var parseError *parseArgsError
	if !errors.As(err, &parseError) {
		return nil, err
	}
	match := unknownLongOption.FindStringSubmatch(parseError.message)
	if match == nil {
		return nil, usageError(parseError.message)
	}
	typed := match[1]
	if slices.Contains(registry().FixOptionNames, typed) {
		return nil, usageError("Unknown option --" + typed + " for check. Run loadwise fix --help for preview and edit options.")
	}
	names := []string{}
	for _, option := range registry().CheckOptions {
		names = append(names, option.Name)
	}
	names = append(names, "baseline", "write-baseline", "concurrency", "all-findings")
	didYouMean := ""
	if suggestion, found := system.NearestMatch(typed, names); found {
		didYouMean = " Did you mean --" + suggestion + "?"
	}
	return nil, usageError("Unknown option --" + typed + "." + didYouMean + " Run loadwise check --help for the options.")
}

// ParseCheckArgs is parseCheckArgs of lib/shared/check-args.ts: args are the arguments after `check`. Parse errors
// come back as the raw parseArgs text; ParseCommandLine rewrites them as dispatch does.
func ParseCheckArgs(args []string, cwd string, getenv func(string) string) (*CheckOptions, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if err := rejectFixFlag(args); err != nil {
		return nil, err
	}
	if err := removedEngineOption(args); err != nil {
		return nil, err
	}
	rest, baseline, err := extractBaselineFlags(args)
	if err != nil {
		return nil, err
	}
	parsed, err := parseCheckValues(rest)
	if err != nil {
		return nil, err
	}
	if len(parsed.positionals) > 1 {
		return nil, usageError("check accepts at most one directory.")
	}
	options := &CheckOptions{Values: checkValuesOf(parsed), Baseline: baseline, Cwd: cwd}
	values := &options.Values
	if err := validateFilterFlags(values); err != nil {
		return nil, err
	}
	if options.Format, err = resolveCheckFormat(values); err != nil {
		return nil, err
	}
	if err := validateWatch(values, options.Format, baseline); err != nil {
		return nil, err
	}
	var positional *string
	if len(parsed.positionals) == 1 {
		positional = &parsed.positionals[0]
	}
	if options.Directory, err = resolveProjectDirectory(positional, cwd); err != nil {
		return nil, err
	}
	if err := applyGitScope(options.Directory, values); err != nil {
		return nil, err
	}
	if err := validateBaselineOptions(baseline, values); err != nil {
		return nil, err
	}
	options.Settings, err = LoadWith(LoadOptions{Directory: options.Directory, Explicit: values.Config,
		Ignore: values.Ignore, ConfigFlag: "--config", Cwd: cwd, Getenv: getenv})
	if err != nil {
		return nil, err
	}
	options.Notes = append(options.Notes, options.Settings.Notes...)
	if err := options.selectCheckers(); err != nil {
		return nil, err
	}
	return options, nil
}

func checkValuesOf(parsed *parsedArgs) CheckValues {
	text := func(name string) *string {
		if value, present := parsed.strings[name]; present {
			return &value
		}
		return nil
	}
	list := func(name string) []string {
		if values := parsed.multiples[name]; values != nil {
			return values
		}
		return []string{}
	}
	flag := parsed.booleans
	return CheckValues{
		Help: flag["help"], JSON: flag["json"], Confidence: flag["confidence"], Review: flag["review"],
		Watch: flag["watch"], Online: flag["online"], IncludeContextual: flag["include-contextual"],
		Staged: flag["staged"], Uncommitted: flag["uncommitted"],
		ReportUnusedDismissals: flag["report-unused-dismissals"], ReportCrashes: flag["report-crashes"],
		Verbose: flag["verbose"], Open: flag["open"],
		Format: text("format"), ChangedSince: text("changed-since"), FailOn: text("fail-on"),
		MinImpact: text("min-impact"), Only: text("only"), Skip: text("skip"), Config: text("config"),
		Ignore: list("ignore"), Workspace: list("workspace"),
	}
}

func rejectFixFlag(args []string) error {
	flag, separator := slices.Index(args, "--fix"), slices.Index(args, "--")
	if flag < 0 || (separator >= 0 && flag > separator) {
		return nil
	}
	return usageError("check never changes source files. Run `loadwise fix` to preview automatic edits or `loadwise fix --apply` to apply them. Carry over the project directory, --only checker selection, --config, workspace and Git scope. Use the per-finding commands for more specialized scan filters.")
}

var jsonFile = regexp.MustCompile(`(?i)\.json$`)

// extractBaselineFlags is extractBaselineFlags of lib/shared/reporting/baseline-flags.ts.
func extractBaselineFlags(args []string) ([]string, BaselineOptions, error) {
	var rest []string
	var options BaselineOptions
	separator := slices.Index(args, "--")
	for index := 0; index < len(args); index++ {
		argument := args[index]
		flag := ""
		for _, name := range []string{"--baseline", "--write-baseline"} {
			if argument == name || strings.HasPrefix(argument, name+"=") {
				flag = name
				break
			}
		}
		if flag == "" || (separator >= 0 && separator < index) {
			rest = append(rest, argument)
			continue
		}
		target := &options.Baseline
		if flag == "--write-baseline" {
			target = &options.WriteBaseline
		}
		switch {
		case strings.HasPrefix(argument, flag+"="):
			file := argument[len(flag)+1:]
			if file == "" {
				return nil, options, usageError(flag + " requires a file path.")
			}
			*target = &BaselineFlag{File: &file}
		case index+1 < len(args) && jsonFile.MatchString(args[index+1]) && !strings.HasPrefix(args[index+1], "-"):
			file := args[index+1]
			*target = &BaselineFlag{File: &file}
			index++
		default:
			*target = &BaselineFlag{}
		}
	}
	return rest, options, nil
}

func validateFilterFlags(values *CheckValues) error {
	for _, selector := range values.Workspace {
		if jsTrim(selector) == "" {
			return usageError("--workspace needs a name.")
		}
	}
	if values.FailOn != nil && *values.FailOn != "all" && *values.FailOn != "contract" {
		return usageError("--fail-on must be all or contract.")
	}
	if values.MinImpact != nil && !slices.Contains(impactLevels, *values.MinImpact) {
		return usageError("--min-impact must be one of " + strings.Join(impactLevels, ", ") + ".")
	}
	if values.ReportUnusedDismissals {
		if err := RequireFullScan(values, "--report-unused-dismissals"); err != nil {
			return err
		}
	}
	if values.Uncommitted && (values.Staged || values.ChangedSince != nil) {
		return usageError("Choose one of --uncommitted, --staged, or --changed-since.")
	}
	if values.Staged && values.ChangedSince != nil {
		return usageError("Choose either --staged or --changed-since.")
	}
	return nil
}

// RequireFullScan is requireFullScan of lib/shared/check-args.ts.
func RequireFullScan(values *CheckValues, purpose string) error {
	if values.Staged || values.Uncommitted || values.ChangedSince != nil || len(values.Workspace) > 0 ||
		values.MinImpact != nil || values.Watch {
		return usageError(purpose + " needs a full scan. Remove --staged, --uncommitted, --changed-since, --workspace, --min-impact and --watch.")
	}
	return nil
}

func resolveCheckFormat(values *CheckValues) (string, error) {
	json := values.JSON || ((values.Review || values.Confidence) && values.Format == nil)
	if values.Format != nil && !slices.Contains(checkFormats, *values.Format) {
		return "", usageError("--format must be " + strings.Join(checkFormats, ", ") + ".")
	}
	if json && values.Format != nil && *values.Format != "json" {
		return "", usageError("--json cannot be combined with --format " + *values.Format + ".")
	}
	format := "text"
	if values.Format != nil {
		format = *values.Format
	} else if json {
		format = "json"
	} else if values.Open {
		format = "html"
	}
	if values.Open && format != "html" {
		return "", usageError("--open requires --format html.")
	}
	if values.Confidence && format != "json" {
		return "", usageError("--confidence requires JSON output.")
	}
	if values.Review && format == "text" {
		return "", usageError("--review cannot be combined with --format text. Use JSON or a rendered format such as markdown.")
	}
	return format, nil
}

func validateWatch(values *CheckValues, format string, baseline BaselineOptions) error {
	if !values.Watch {
		return nil
	}
	if values.Open {
		return usageError("--watch cannot be combined with --open.")
	}
	if values.Review || values.Staged || values.Uncommitted || values.ChangedSince != nil || baseline.WriteBaseline != nil {
		return usageError("--watch cannot be combined with --review, --write-baseline, or Git change filters.")
	}
	if format != "text" && format != "json" && format != "editor" {
		return usageError("--watch supports text, JSON, and editor output.")
	}
	return nil
}

func resolveProjectDirectory(positional *string, cwd string) (string, error) {
	given := "."
	if positional != nil {
		given = *positional
	}
	directory := resolvePath(cwd, given)
	info, err := observed.Stat(directory)
	if err != nil {
		if positional != nil {
			return "", usageError("No such project directory: " + *positional)
		}
		return "", usageError("No such project directory: " + directory)
	}
	if !info.IsDir() {
		return "", usageError("Expected a project directory. Pass the folder containing the file or use loadwise check --changed-since <ref> for changed lines.")
	}
	return directory, nil
}

var lineBreak = regexp.MustCompile(`\r?\n`)

func requireWorkTree(directory, flag string) error {
	inside, err := runGit(directory, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return err
	}
	if jsTrim(inside.Stdout) == "true" {
		return nil
	}
	if silent := inside.SilentFailure(); silent != "" {
		return newError(silent + ".")
	}
	reason := lineBreak.Split(jsTrim(inside.Stderr), 2)[0]
	if reason != "" {
		reason = " (" + reason + ")"
	}
	return usageError(flag + " requires a Git repository" + reason + ".")
}

func applyGitScope(directory string, values *CheckValues) error {
	if values.Staged || values.ChangedSince != nil {
		flag := "--changed-since"
		if values.Staged {
			flag = "--staged"
		}
		if err := requireWorkTree(directory, flag); err != nil {
			return err
		}
	}
	if !values.Uncommitted {
		return nil
	}
	head, err := runGit(directory, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return err
	}
	// Asked to be quiet, git ends with 1 where there is no such commit.
	if silent := head.SilentFailure(); silent != "" && *head.Status != 1 {
		return newError(silent + ".")
	}
	if !head.OK {
		return usageError("--uncommitted requires a Git repository with an existing HEAD commit.")
	}
	since := "HEAD"
	values.ChangedSince = &since
	return nil
}

func validateBaselineOptions(baseline BaselineOptions, values *CheckValues) error {
	if baseline.Baseline != nil && baseline.WriteBaseline != nil {
		return usageError("Choose either --baseline or --write-baseline.")
	}
	if baseline.WriteBaseline != nil && (values.Staged || values.ChangedSince != nil) {
		return usageError("--write-baseline records every finding; it cannot be combined with --staged, --uncommitted, or --changed-since.")
	}
	return nil
}

func (o *CheckOptions) selectCheckers() error {
	only, skip := o.Values.Only, o.Values.Skip
	if only == nil && skip == nil {
		if o.Settings.Checkers != nil {
			joined := strings.Join(o.Settings.Checkers, ",")
			only = &joined
		}
		if slices.Contains(o.Settings.Checkers, "perf") && !slices.Contains(o.Settings.Checkers, "rel") {
			o.Notes = append(o.Notes, terminalSafe("Note: \"checkers\" in "+o.Settings.Filename+
				" lists perf but not rel; floating promises, races, timeouts and other reliability rules now run under rel. Add \"rel\" to keep them."))
		}
	}
	selected, err := SelectPillars(only, skip)
	o.Selected = selected
	return err
}

// SelectPillars is selectPillars of lib/shared/reporting/pillars.ts: the checker names --only and --skip select.
func SelectPillars(only, skip *string) ([]string, error) {
	if only != nil && skip != nil {
		return nil, usageError("Choose either --only or --skip.")
	}
	if only != nil {
		chosen, err := namesIn(*only, "--only")
		if err != nil {
			return nil, err
		}
		if len(chosen) == 0 {
			return nil, usageError("--only needs at least one name.")
		}
		return slices.DeleteFunc(slices.Clone(CheckerNames), func(name string) bool { return !chosen[name] }), nil
	}
	skipped := map[string]bool{}
	if skip != nil {
		var err error
		if skipped, err = namesIn(*skip, "--skip"); err != nil {
			return nil, err
		}
	}
	selected := slices.DeleteFunc(slices.Clone(CheckerNames), func(name string) bool { return skipped[name] })
	if len(selected) == 0 {
		return nil, usageError("--skip leaves nothing to check.")
	}
	return selected, nil
}

func namesIn(list, flag string) (map[string]bool, error) {
	names := map[string]bool{}
	for _, item := range strings.Split(list, ",") {
		selector := jsTrim(item)
		if selector == "" {
			continue
		}
		index := slices.Index(CheckerNames, selector)
		if index < 0 {
			index = slices.Index(PillarOrder, selector)
		}
		if index < 0 {
			quoted := strings.NewReplacer("\u0085", " ", "\u2028", " ", "\u2029", " ").Replace(jskit.JSONStringify(selector))
			return nil, usageError("Unknown " + flag + " name " + quoted + "; use " + strings.Join(CheckerNames, ", ") + ".")
		}
		names[CheckerNames[index]] = true
	}
	return names, nil
}

// PillarName is the report name (jsonKey) of a checker name.
func PillarName(checker string) string {
	if index := slices.Index(CheckerNames, checker); index >= 0 {
		return PillarOrder[index]
	}
	return ""
}
