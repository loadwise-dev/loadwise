package checkrun

// `loadwise perf`, `rel`, `maint`, `sec` and `a11y` in one Go process: each is the one child `loadwise check` runs
// for its checker, on the command line it was given.

import (
	"cmp"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/changes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/formats"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler"
)

// standaloneRun is one standalone checker run.
type standaloneRun struct {
	context *Context
	setup   scanSetup
	options Options
	args    *standaloneArgs
	getenv  func(string) string
	// stderr is what the command printed before its checker's run.
	stderr strings.Builder
	// renderFailure is a structured format that could not be rendered.
	renderFailure error
	// watch is set for one refresh of a --watch command.
	watch *watchScan
	// fix is set for the scan of a --fix command, whose edits the Node CLI applies.
	fix *fixScan
}

// RunStandalone runs `loadwise perf|rel|maint|sec|a11y` as Options describe; Argv starts with the checker.
func RunStandalone(options Options) (*Result, error) {
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	run := &standaloneRun{options: options, getenv: getenv}
	if getenv(watchScanVariable) == "1" {
		var err error
		if run.watch, err = readWatchScan(os.Stdin); err != nil {
			return nil, err
		}
	}
	// Only the timeouts of this run count.
	system.TakeGitTimeouts()
	result, err := run.run()
	if err != nil {
		return run.failure(err)
	}
	if notes := timedOutGitNotes(); len(notes) > 0 {
		result.Stderr += strings.Join(notes, "\n") + "\n"
		result.Code = invalidInputCode
	}
	// A format that cannot be rendered, such as one that cannot resolve the repository.
	if run.renderFailure != nil {
		return run.failure(commandError(run.renderFailure.Error()))
	}
	return result, nil
}

func (s *standaloneRun) run() (*Result, error) {
	argv, err := lwconfig.Preprocess(s.options.Argv, s.getenv)
	if err != nil {
		return nil, err
	}
	if len(argv) == 0 || standaloneUsage[argv[0]] == "" {
		return nil, lwconfig.NewUsageError("The scan engine runs perf, rel, maint, sec and a11y.")
	}
	fixScanning := s.getenv(fixScanVariable) == "1"
	args, err := parseStandalone(argv[0], argv[1:], fixScanning)
	if err != nil {
		return nil, err
	}
	s.args = args
	if fixScanning && args.Booleans["fix"] {
		s.fix = &fixScan{}
	}
	s.setup = newScanContext(s.options, s.getenv)
	s.context = s.setup.context
	s.context.standalone = s
	if args.Booleans["help"] {
		return &Result{Stdout: standaloneUsage[args.command] + "\n"}, nil
	}
	if args.command == maintCommand {
		return s.maint()
	}
	return s.source()
}

// usageFailures start the failures a checker throws as a CliUsageError.
var usageFailures = []string{plan.NoSourceFiles, "Project config does not exist:", "No tsconfig.json or jsconfig.json in",
	"--workspace needs", "--workspace found", plan.SourceFileErrorPrefix}

// commandError is the failure a command throws with message.
func commandError(message string) *lwconfig.Error {
	starts := func(prefix string) bool { return strings.HasPrefix(message, prefix) }
	// A selection that names no package is the command line's mistake, not a fault of Loadwise.
	if cliUsageErrors[message] || slices.ContainsFunc(usageFailures, starts) || strings.Contains(message, " is a directory; pass it with -p ") ||
		strings.Contains(message, " matches no workspace package.") {
		return lwconfig.NewUsageError(message)
	}
	return lwconfig.NewError(message)
}

// failure is what bin/loadwise.ts prints for an error a command throws.
func (s *standaloneRun) failure(err error) (*Result, error) {
	var failure *lwconfig.Error
	var planned *plan.Error
	var refresh *watchFailure
	switch {
	case errors.As(err, &refresh):
		failure = lwconfig.NewError(refresh.message)
	case errors.As(err, &failure):
	case errors.As(err, &planned):
		failure = commandError(planned.Message)
	default:
		return nil, err
	}
	printed := failure.Stderr()
	if s.watch != nil {
		printed = system.TerminalSafe(failure.Message) + "\n"
	}
	var request LauncherRequest
	if strings.Count(printed, "\n") > 1 && reportsCrashes(s.options.Argv, s.getenv) {
		// Node reports the crash in place of the hint about reporting it.
		printed, request.CrashReport = strings.TrimSuffix(printed, unexpectedErrorNote+"\n"), true
	}
	return &Result{Stderr: s.stderr.String() + printed, Code: failure.ExitCode(), Launcher: request}, nil
}

func (s *standaloneRun) note(lines ...string) {
	for _, line := range lines {
		s.stderr.WriteString(line + "\n")
	}
}

func (s *standaloneRun) resolve(name string) string { return s.context.Env.Resolve(name) }

// checkOptions are the parsed options in the form the plan and the finish read.
func (s *standaloneRun) checkOptions(directory string) *lwconfig.CheckOptions {
	args := s.args
	check := &lwconfig.CheckOptions{
		Values: lwconfig.CheckValues{
			Staged:            args.staged,
			ChangedSince:      args.value("changed-since"),
			Workspace:         args.Multiples["workspace"],
			Ignore:            args.Multiples["ignore"],
			IncludeContextual: args.Booleans["include-contextual"],
			MinImpact:         args.value("min-impact"),
			FailOn:            args.value("fail-on"),
			Online:            args.Booleans["online"],
			JSON:              args.Booleans["json"],
			Config:            args.value("loadwise-config"),
		},
		Format:     args.format,
		Directory:  directory,
		Selected:   []string{args.command},
		Baseline:   args.baseline,
		Cwd:        s.options.Cwd,
		Standalone: &lwconfig.StandaloneOptions{Fix: s.fix != nil},
	}
	check.FixSelection = s.namedIDs()
	s.context.check = check
	s.context.startDismissals(directory)
	return check
}

func (s *standaloneRun) planOptions() plan.Options {
	session := s.context.Session
	options := plan.Options{PackageRoot: s.options.PackageRoot, Engine: s.setup.engine, FS: session.FS(),
		Polyglot: polyglotScan(s.options.PackageRoot), HoldPolyglot: session.HoldPolyglot,
		StartSchemaScan: s.context.startSourceExtras, AstroDocument: astrocompiler.ParseDocument}
	// A fix edits the project while the session lives.
	if s.fix == nil {
		options.ShareDirectories = func(directories *files.Directories) { session.ShareDirectories(directories) }
	}
	return options
}

// changedScope is readChangedScope of cli-output.ts, or changedScope of security/cli.ts.
func (s *standaloneRun) changedScope() (*plan.ChangedScope, error) {
	if !s.args.changed {
		return nil, nil
	}
	ref := s.args.text("changed-since")
	lines, notices, err := changes.CollectProjectChangedLines(changes.SourceChangeOptions{Staged: s.args.staged, Ref: ref,
		AllFiles: s.args.command != relCommand, NoticedRefs: map[string]bool{}}, s.args.text("project"), s.options.Cwd)
	s.note(notices...)
	if err != nil {
		return nil, commandError(err.Error())
	}
	return &plan.ChangedScope{Source: lines, Staged: s.args.staged, Ref: ref}, nil
}

// snapshot is loadSchemaSnapshot of cli-scan.ts: the --schema file, validated.
func (s *standaloneRun) snapshot() ([]byte, error) {
	name := s.args.value("schema")
	if name == nil {
		return nil, nil
	}
	return readSnapshot(s.resolve(*name))
}

// readSnapshot reads and validates a --schema file.
func readSnapshot(filename string) ([]byte, error) {
	data, err := observed.ReadFile(filename)
	if errors.Is(err, iofs.ErrNotExist) {
		return nil, plain(fmt.Sprintf("ENOENT: no such file or directory, open '%s'", filename))
	}
	if info, statErr := observed.Stat(filename); err != nil && statErr == nil && info.IsDir() {
		return nil, plain("EISDIR: illegal operation on a directory, read")
	}
	if err != nil {
		return nil, plain(nodeMessage(err))
	}
	data = []byte(strings.TrimPrefix(system.DecodeUTF8(data), "\uFEFF"))
	if _, err := schema.ValidateSnapshot(data); err != nil {
		return nil, commandError(err.Error())
	}
	return data, nil
}

// source runs `loadwise perf`, `rel`, `sec` or `a11y`.
func (s *standaloneRun) source() (*Result, error) {
	args, c := s.args, s.context
	command, project := args.command, args.text("project")
	scope, err := s.changedScope()
	if err != nil {
		return nil, err
	}
	// `sec` reads the changes before it rejects a baseline of them.
	if command == secCommand && args.baseline.WriteBaseline != nil && scope != nil {
		return nil, plain(writeBaselineScoped)
	}
	input := s.resolve(project)
	if info, err := observed.Stat(input); err == nil && !info.IsDir() {
		input = filepath.Dir(input)
	}
	check := s.checkOptions(input)
	if check.Standalone.Snapshot, err = s.snapshot(); err != nil {
		return nil, err
	}
	// Security alone answers the other formats with a scan.
	if scope != nil && len(scope.Source) == 0 && !args.Booleans["online"] &&
		(command != secCommand || args.format == "text" || args.format == "json") {
		return s.emptyScope(project)
	}
	named := args.Positionals
	_, markup := workspace.PartitionMarkup(command, named)
	check.Standalone.NamedFiles = len(named) > 0
	if policy := args.value("policy"); policy != nil {
		check.Standalone.PolicyFile = s.resolve(*policy)
	}
	if scope != nil {
		check.IsChangedFile = func(file string) bool {
			_, changed := scope.Source[system.FileKey(file)]
			return changed
		}
	}
	var discovered *workspace.Source
	var discoveryNotes []string
	configure := func(source *workspace.Source) error {
		discovered, discoveryNotes = source, slices.Clone(source.Notes)
		settings, err := s.sourceSettings(s.resolve(source.Directory))
		if err != nil {
			return err
		}
		if filename := check.Standalone.PolicyFile; filename != "" {
			if _, err := lwconfig.LoadQueryPolicy(filename); err != nil {
				return err
			}
		}
		check.Settings, check.Directory = settings, s.resolve(source.Directory)
		source.Notes = append(source.Notes, settings.Notes...)
		if s.watch != nil {
			return s.requireWatchedConfig()
		}
		return nil
	}
	// A folder whose settings cannot be read fails in configure.
	folderSettings := sync.OnceValues(func() (*lwconfig.Settings, error) { return s.sourceSettings(input) })
	isIgnored := func(file string) bool {
		settings, err := folderSettings()
		return err == nil && settings.IsIgnored(s.options.Cwd, file, false)
	}
	check.Standalone.ProgramsOnly = s.watch != nil
	options := s.planOptions()
	if len(named) > 0 {
		options.StartSchemaScan = nil
	}
	built, err := options.BuildStandaloneSource(s.options.Cwd, s.options.Argv, check, plan.StandaloneSource{Command: command, Project: cmp.Or(project, "."),
		Named: named, Markup: markup, Argv: s.childArgv(), Configure: configure, IsIgnored: isIgnored}, s.getenv)
	if err != nil {
		if discovered != nil {
			s.note(discoveryNotes...)
		} else if built != nil {
			s.note(built.Notes...)
		}
		return nil, err
	}
	if scope != nil {
		built.ChangedLines = scope
	}
	c.Plan = built
	child := &built.Children[0]
	var failed error
	switch {
	case child.Err != nil:
		failed = child.Err
	case child.Source != nil && child.Source.Failure != nil:
		failure := childFailure{message: child.Source.Failure.Message, internal: child.Source.Failure.Internal}
		failed = commandError(failure.describe([]string{command}))
	}
	if failed != nil {
		s.note(child.Notes...)
		return nil, failed
	}
	if s.watch != nil && child.Source != nil {
		if err := s.requireParsedSources(child.Source); err != nil {
			s.note(child.Notes...)
			return nil, err
		}
	}
	runs, err := c.childRun(child)
	if err != nil {
		return nil, err
	}
	result, err := s.result(runs[command])
	if err != nil {
		return nil, err
	}
	// A refresh does not ask editors to rescan.
	if command != secCommand && s.watch == nil && s.fix == nil {
		s.notifyEditor(project)
	}
	return result, nil
}

func (s *standaloneRun) notifyEditor(input string) {
	s.context.notifyEditor(s.resolve(input))
}

// childArgv is the checker's command line as check builds one, which parseSourceArgv and the file scans read.
func (s *standaloneRun) childArgv() []string {
	args := s.args
	argv := []string{args.command}
	if project := args.value("project"); project != nil {
		argv = append(argv, "-p", *project)
	}
	for _, name := range []string{"loadwise-config", "fail-on", "min-impact", "changed-since"} {
		if value := args.value(name); value != nil {
			argv = append(argv, "--"+name+"="+*value)
		}
	}
	for _, name := range []string{"ignore", "workspace"} {
		for _, value := range args.Multiples[name] {
			argv = append(argv, "--"+name+"="+value)
		}
	}
	// The checker's run is in JSON's shape for every format but text; adjustSource sets the one asked for.
	if args.format != "text" {
		argv = append(argv, "--json")
	}
	for _, name := range []string{"include-contextual", "staged", "online"} {
		if args.Booleans[name] {
			argv = append(argv, "--"+name)
		}
	}
	return argv
}

// result is the command's output from its checker's run, with the agent review prompt bin/loadwise.ts adds.
func (s *standaloneRun) result(run *text.ChildRun) (*Result, error) {
	c := s.context
	stderr := s.stderr.String() + run.Stderr
	var notices dismissalNotices
	notices.add(c.Env.Dismissals)
	stderr = notices.String() + stderr
	// The Node CLI adds the prompt once it has applied a --fix.
	if s.fix == nil && c.promptsReview() {
		stderr += reviewPrompt + "\n"
	}
	stdout := run.Stdout
	if s.args.format == "text" {
		stdout = c.reportText(stdout)
	}
	return &Result{Stdout: stdout, Stderr: s.setup.verdicts.Announcement() + stderr, Code: run.Code,
		Launcher: LauncherRequest{CrashReport: c.crashed.Load()}}, nil
}

// emptyScope is reportEmptyScope of cli-scan.ts, or printEmptyChangedScope of security/cli.ts: nothing changed, so
// nothing is scanned.
func (s *standaloneRun) emptyScope(project string) (*Result, error) {
	if selectors := s.args.Multiples["workspace"]; len(selectors) > 0 {
		root := s.resolve(project)
		if info, err := observed.Stat(root); err != nil || !info.IsDir() || len(s.args.Positionals) > 0 {
			return nil, usage("--workspace needs a monorepo directory.")
		}
		if _, err := workspace.SelectedDirectoriesFrom(s.options.Cwd, root, selectors); err != nil {
			return nil, commandError(err.Error())
		}
	}
	if ignore := s.args.Multiples["ignore"]; len(ignore) > 0 || s.args.value("loadwise-config") != nil {
		directory, err := workspace.SourceSettingsDirectory(s.options.Cwd, project)
		if err != nil {
			return nil, commandError(err.Error())
		}
		settings, err := lwconfig.LoadSourceSettings(directory, s.args.value("loadwise-config"), ignore, s.getenv)
		if err != nil {
			return nil, err
		}
		s.note(settings.Notes...)
	}
	if policy := s.args.value("policy"); policy != nil {
		if _, err := lwconfig.LoadQueryPolicy(s.resolve(*policy)); err != nil {
			return nil, err
		}
	}
	security := s.args.command == secCommand
	run := &text.ChildRun{}
	switch {
	case s.args.format == "text" && security:
		run.Stdout = "No changed JavaScript or TypeScript files.\n"
	case s.args.format == "text":
		run.Stdout = "No changed files to check.\n"
	case s.args.format == "json" && security:
		run.Stdout = `{"scannedFiles":0,"findings":[],"engine":"go"}` + "\n"
	case s.args.format == "json":
		run.Stdout = `{"scannedFiles":0,"findings":[]}` + "\n"
	default:
		report := jsv.NewObject()
		report.Set("scannedFiles", float64(0))
		report.Set("findings", []any{})
		output := s.render(s.args.format, []text.Entry{{Pillar: checkerKeys[s.args.command], Root: s.options.Cwd, Report: report}})
		if output != "" {
			run.Stdout = output + "\n"
		}
	}
	return s.result(run)
}

// render renders the reports in the requested format.
func (s *standaloneRun) render(format string, entries []text.Entry) string {
	converted := make([]formats.Entry, len(entries))
	for index, entry := range entries {
		converted[index] = formats.Entry{Pillar: entry.Pillar, Root: entry.Root,
			RepositoryDirectory: entry.RepositoryDirectory, Report: entry.Report, Coverage: entry.Coverage}
	}
	output, err := formats.Render(format, converted, formats.NativeHost(osFS{}, s.options.Cwd))
	if err != nil {
		s.renderFailure = err
	}
	return output
}

// adjustSource sets what a standalone report has and check's child does not: the format it was asked for.
func (s *standaloneRun) adjustSource(run *finish.SourceRun) {
	run.HasProject = run.Project != ""
	run.Output.Format = s.args.format
	run.Output.Render = s.render
	if s.fix != nil {
		run.Replace = s.sourceFixScan
	}
	// A watch report names no fix command and no engine.
	if s.watch != nil {
		run.Output.FixCommand = ""
		run.Result.Delete("engine")
	}
}

// namedPaths are the files the scan was limited to; nil for check and for a scan of a project.
func (s *standaloneRun) namedPaths() []string {
	if s == nil || s.args.command == maintCommand {
		return nil
	}
	var paths []string
	for _, name := range s.args.Positionals {
		paths = append(paths, s.resolve(name))
	}
	return paths
}

// fixCommand is the fix command suggested for a report of project ("" without -p).
func (s *standaloneRun) fixCommand(command, project string) string {
	args := s.args
	if args.changed {
		if len(args.Positionals) > 0 {
			return ""
		}
		return s.changedFixCommand(command, project)
	}
	inputs := sourceFixInputs(project, args.Multiples["workspace"])
	add := func(flag, name string) {
		if value := args.value(name); value != nil && *value != "" {
			inputs = append(inputs, text.OptionArguments(flag, *value)...)
		}
	}
	add("--policy", "policy")
	add("--loadwise-config", "loadwise-config")
	switch {
	case command == perfCommand || command == relCommand:
		add("--schema", "schema")
		add("--engine", "engine")
	case command == a11yCommand && args.text("engine") == "go":
		add("--engine", "engine")
	}
	for _, file := range args.Positionals {
		if strings.HasPrefix(file, "-") {
			file = "./" + file
		}
		inputs = append(inputs, file)
	}
	parts := []string{"npx loadwise " + command}
	for _, input := range inputs {
		parts = append(parts, text.QuoteArgument(input, s.context.Env.Path.IsWindows()))
	}
	return strings.Join(parts, " ")
}

// changedFixCommand is changedFixCommand of fix-command.ts: the unified `fix` command takes a folder and settings,
// so it is printed only when those repeat this scan.
func (s *standaloneRun) changedFixCommand(command, project string) string {
	if s.args.text("policy") != "" || s.args.text("schema") != "" {
		return ""
	}
	directory := project
	if project != "" {
		if info, err := observed.Stat(s.resolve(project)); err != nil || !info.IsDir() {
			name := filepath.Base(project)
			if name != "tsconfig.json" && name != "jsconfig.json" {
				return ""
			}
			directory = filepath.Dir(project)
			companion := "jsconfig.json"
			if name == companion {
				companion = "tsconfig.json"
			}
			folder := s.resolve(directory)
			if _, err := observed.Stat(filepath.Join(folder, companion)); err == nil || workspace.HasWorkspaceDeclaration(folder) {
				return ""
			}
		}
	}
	values := sourceValues{loadwiseConfig: s.args.text("loadwise-config"), workspace: s.args.Multiples["workspace"],
		staged: s.args.staged, changedSince: s.args.text("changed-since")}
	return s.context.changedFixCommand(command, directory, values)
}
