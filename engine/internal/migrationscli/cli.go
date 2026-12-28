// Package migrationscli implements `loadwise rel migrations` in Go using internal/rules/rel/migrations.
package migrationscli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/migrations"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const (
	baselineVersion = 1
	baselineReason  = "Migration predates the baseline."
	gitOutputLimit  = 64 * 1024 * 1024
	usageText       = "Usage:\n  loadwise rel migrations [paths...] [--changed-since <git-ref>] [--baseline <file>] [--write-baseline] [--dialect postgres|mysql|sqlite|sqlserver] [--json] [--all-findings] [--ignore rule-id] [--min-impact low|medium|high|critical]\n\nWith no paths, find Prisma, Drizzle, TypeORM, Knex and Sequelize migrations under the current directory.\nOnly new migrations fail. --changed-since <ref> enforces files added or modified since the merge base of <ref> and HEAD, plus untracked files.\nOtherwise loadwise.migrations-baseline.json in the current directory (or --baseline <file>) lists accepted migrations; --write-baseline writes it.\nFindings in other migrations are contextual: counted, listed with --all-findings (alias --include-contextual), never exit 1.\n--min-impact reports only findings at that impact level or above; the rest do not count toward the exit code.\nMigration checks read files only and never connect to a database.\nExit codes: 0 passed, 1 findings in enforced migrations, 2 invalid input or configuration."
)

var validDialects = map[string]bool{
	"postgres":  true,
	"mysql":     true,
	"sqlite":    true,
	"sqlserver": true,
}

var dialectLabels = map[string]string{
	"postgres":  "PostgreSQL",
	"mysql":     "MySQL",
	"sqlite":    "SQLite",
	"sqlserver": "SQL Server",
}

var impactLevels = []string{"low", "medium", "high", "critical"}

// Options configures one invocation of `rel migrations`.
type Options struct {
	Cwd  string
	Args []string
}

// Result holds the captured stdout, stderr, and exit code.
type Result struct {
	Stdout string
	Stderr string
	Code   int
}

type parsedOptions struct {
	help              bool
	hasChangedSince   bool
	changedSince      string
	hasBaseline       bool
	baseline          string
	writeBaseline     bool
	hasDialect        bool
	dialect           string
	json              bool
	includeContextual bool
	ignore            []string
	hasMinImpact      bool
	minImpact         string
	positionals       []string
}

type finishSourcesAdapter struct{}

func (finishSourcesAdapter) Read(absolute string) (string, bool) {
	raw, err := observed.ReadFile(absolute)
	if err != nil {
		return "", false
	}
	return system.DecodeUTF8(raw), true
}

func (finishSourcesAdapter) Tree(string) *ast.SourceFile { return nil }

func pathFlavor() nodepath.Flavor {
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

func realpathNative(p string) (string, bool) {
	// Unlike filepath.EvalSymlinks, this follows Windows junctions as Node's realpath does.
	resolved, err := observed.Realpath(p)
	if err != nil {
		return "", false
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", false
	}
	return abs, true
}

func newFinishEnv(cwd string) *finish.Env {
	tempDir := os.TempDir()
	tempRoot, _ := realpathNative(tempDir)
	homeDir, _ := os.UserHomeDir()
	homeRoot, _ := realpathNative(homeDir)
	return &finish.Env{
		Cwd:      cwd,
		Path:     pathFlavor(),
		Sources:  finishSourcesAdapter{},
		Realpath: realpathNative,
		FS:       observed.FS(),
		TempDir:  tempDir,
		TempRoot: tempRoot,
		HomeRoot: homeRoot,
	}
}

var commandOptions = []lwconfig.Option{
	{Name: "help", Type: "boolean", Short: "h"},
	{Name: "changed-since", Type: "string"},
	{Name: "baseline", Type: "string"},
	{Name: "write-baseline", Type: "boolean"},
	{Name: "dialect", Type: "string"},
	{Name: "json", Type: "boolean"},
	{Name: "include-contextual", Type: "boolean"},
	{Name: "ignore", Type: "string", Multiple: true},
	{Name: "min-impact", Type: "string"},
}

func parseOptions(argv []string) (parsedOptions, error) {
	values, err := lwconfig.ParseArgs(argv, commandOptions)
	if err != nil {
		return parsedOptions{}, lwconfig.NameUnknownOption(err, "rel migrations", usageText)
	}
	opts := parsedOptions{
		help:              values.Booleans["help"],
		writeBaseline:     values.Booleans["write-baseline"],
		json:              values.Booleans["json"],
		includeContextual: values.Booleans["include-contextual"],
		ignore:            values.Multiples["ignore"],
		positionals:       values.Positionals,
	}
	opts.changedSince, opts.hasChangedSince = values.Strings["changed-since"]
	opts.baseline, opts.hasBaseline = values.Strings["baseline"]
	opts.dialect, opts.hasDialect = values.Strings["dialect"]
	opts.minImpact, opts.hasMinImpact = values.Strings["min-impact"]
	if opts.hasDialect && !validDialects[opts.dialect] {
		return opts, errors.New("--dialect must be postgres, mysql, sqlite, or sqlserver.")
	}
	if opts.hasMinImpact && !slices.Contains(impactLevels, opts.minImpact) {
		return opts, errors.New("--min-impact must be one of " + strings.Join(impactLevels, ", ") + ".")
	}
	for _, ruleID := range opts.ignore {
		if !migrations.IsKnownRule(ruleID) {
			return opts, errors.New("Unknown migration rule: " + ruleID)
		}
	}
	if opts.writeBaseline && opts.hasChangedSince {
		return opts, errors.New("--write-baseline records every migration; it cannot be combined with --changed-since.")
	}
	return opts, nil
}

func displayPath(file string, cwd string) string {
	flavor := pathFlavor()
	relative := flavor.Relative(cwd, cwd, file)
	if relative != "" && !system.IsParentRelative(relative) && !flavor.IsAbsolute(relative) {
		return system.ToPosixPath(relative)
	}
	return system.ToPosixPath(file)
}

func canonicalPath(target string) string {
	resolved, err := filepath.Abs(target)
	if err != nil {
		resolved = target
	}
	// Not filepath.EvalSymlinks: it leaves a Windows junction unresolved, while git reports the real path.
	resolved = filepath.FromSlash(observed.FS().Realpath(tspath.NormalizePath(resolved)))
	if runtime.GOOS == "windows" {
		return strings.ToLower(resolved)
	}
	return resolved
}

func splitNul(output string) []string {
	parts := strings.Split(output, "\x00")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return kept
}

func changedPathsFromNameStatus(output string) []string {
	fields := splitNul(output)
	paths := []string{}
	index := 0
	for index < len(fields) {
		status := fields[index]
		pathCount := 1
		if len(status) > 0 && (status[0] == 'R' || status[0] == 'C') {
			pathCount = 2
		}
		if status != "R100" && index+pathCount < len(fields) {
			paths = append(paths, fields[index+pathCount])
		}
		index += pathCount + 1
	}
	return paths
}

func runGitStrict(cwd string, args []string) (string, error) {
	maxBuffer := gitOutputLimit
	result := system.RunGit(cwd, args, system.GitRunOptions{UseCwd: true, MaxBuffer: &maxBuffer})
	if result.Error != nil {
		return "", result.Error
	}
	if !result.OK {
		if result.Stderr != "" {
			return "", gitAnsweredNo(strings.TrimSpace(result.Stderr))
		}
		return "", gitAnsweredNo("git command failed")
	}
	return result.Stdout, nil
}

// gitAnsweredNo is git's own refusal, unlike the error of a git that did not run to its end.
type gitAnsweredNo string

func (refusal gitAnsweredNo) Error() string { return string(refusal) }

func changedFilesSince(ref string, cwd string) (map[string]bool, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return nil, errors.New(`--changed-since needs a git ref such as origin/main; refs starting with "-" are rejected.`)
	}
	// A process that is not a maint or files scan refuses git until it asks for it.
	defer scanservice.EnableGit()()
	top, err := system.RepositoryTop(cwd, gitOutputLimit)
	if err != nil {
		return nil, err
	}
	unresolved := fmt.Errorf(
		"Cannot resolve git ref `%s` or its merge base with HEAD. In a shallow CI clone, fetch full history "+
			"(`git fetch --unshallow`, or `fetch-depth: 0` in actions/checkout) and the branch you compare against.",
		ref,
	)
	withoutCommit := func(err error) error {
		if _, answered := err.(gitAnsweredNo); answered {
			return unresolved
		}
		return err
	}
	resolvedOut, err := runGitStrict(top, []string{"rev-parse", "--verify", "--quiet", "--end-of-options", ref + "^{commit}"})
	if err != nil {
		return nil, withoutCommit(err)
	}
	baseOut, err := runGitStrict(top, []string{"merge-base", "--end-of-options", strings.TrimSpace(resolvedOut), "HEAD"})
	if err != nil {
		return nil, withoutCommit(err)
	}
	base := strings.TrimSpace(baseOut)
	diffOut, err := runGitStrict(top, []string{"diff", "--name-status", "-z", "--diff-filter=ACMRT", "--end-of-options", base})
	if err != nil {
		return nil, err
	}
	untrackedOut, err := runGitStrict(top, []string{"ls-files", "--others", "--exclude-standard", "--full-name", "-z"})
	if err != nil {
		return nil, err
	}
	changed := map[string]bool{}
	for _, rel := range changedPathsFromNameStatus(diffOut) {
		changed[canonicalPath(filepath.Join(top, rel))] = true
	}
	for _, rel := range splitNul(untrackedOut) {
		changed[canonicalPath(filepath.Join(top, rel))] = true
	}
	return changed, nil
}

func writeBaselineFile(baselineFile string, loaded []migrations.LoadedMigration) (int, error) {
	type entry struct {
		key  string
		hash string
	}
	entries := make([]entry, 0, len(loaded))
	for _, m := range loaded {
		entries = append(entries, entry{
			key:  migrations.BaselineKey(baselineFile, m.Path),
			hash: migrations.HashMigration(m.Text),
		})
	}
	slices.SortStableFunc(entries, func(left, right entry) int {
		return jskit.LocaleCompareNumeric(left.key, right.key)
	})
	files := jsv.NewObject()
	for _, e := range entries {
		files.Set(e.key, e.hash)
	}
	doc := jsv.NewObject()
	doc.Set("version", baselineVersion)
	doc.Set("files", files)
	content := jsv.MustStringify(doc, 2) + "\n"
	if err := fixwrite.WriteFileAtomic(baselineFile, content, nil); err != nil {
		return 0, writeFailure(filepath.FromSlash(baselineFile), err)
	}
	return len(entries), nil
}

// writeFailure words a failed fs.writeFileSync as Node does.
func writeFailure(file string, err error) error {
	code := system.ErrorCode(err)
	if info, statErr := observed.Stat(file); statErr == nil && info.IsDir() {
		code = "EISDIR"
	}
	description, known := writeFailureDescriptions[code]
	if !known {
		return err
	}
	return errors.New(code + ": " + description + ", open '" + file + "'")
}

// writeFailureDescriptions are libuv's words for the codes opening a file to write gives.
var writeFailureDescriptions = map[string]string{
	"EISDIR": "illegal operation on a directory", "ENOENT": "no such file or directory", "ENOTDIR": "not a directory",
	"EACCES": "permission denied", "EPERM": "operation not permitted", "EBUSY": "resource busy or locked",
}

func formatText(scannedFiles int, findings []*jsv.Object, contextualCount int, includeContextual bool) string {
	var out strings.Builder
	printLine := func(line string) {
		out.WriteString(system.TerminalSafe(line))
		out.WriteByte('\n')
	}
	printGroup := func(shown []*jsv.Object) {
		for _, finding := range shown {
			file := finding.Str("file")
			line := finish.JSString(finding.Get("line"))
			column := finish.JSString(finding.Get("column"))
			impactLevel := finding.Str("impactLevel")
			message := finding.Str("message")
			contextualReason := finding.Str("contextualReason")
			suffix := ""
			if contextualReason != "" {
				suffix = " (" + contextualReason + ")"
			}
			printLine(fmt.Sprintf("%s:%s:%s %s %s: %s%s", file, line, column, text.FindingLabel(finding), impactLevel, message, suffix))
		}
	}
	text.PrintFindingSections(findings, includeContextual, printGroup, printLine)
	out.WriteString(fmt.Sprintf("%d migration file(s) checked, %d finding(s).\n", scannedFiles, len(findings)))
	if contextualCount > 0 && !includeContextual {
		out.WriteString(text.HiddenFindingsLine(float64(contextualCount), false))
		out.WriteByte('\n')
	}
	return out.String()
}

func failCLI(stderr *strings.Builder, err error) Result {
	stderr.WriteString(system.TerminalSafe(err.Error()))
	stderr.WriteByte('\n')
	return Result{Stderr: stderr.String(), Code: 2}
}

// Run executes `loadwise rel migrations <args>` in opts.Cwd.
func Run(opts Options) Result {
	var stderr strings.Builder
	args, err := lwconfig.Preprocess(opts.Args, os.Getenv)
	if err != nil {
		return Result{Stderr: err.Error() + "\n", Code: 2}
	}
	parsed, err := parseOptions(args)
	if err != nil {
		return failCLI(&stderr, err)
	}
	if parsed.help {
		return Result{Stdout: usageText + "\n", Code: 0}
	}

	fs := observed.FS()
	rootNorm := tspath.NormalizePath(opts.Cwd)
	flavor := pathFlavor()

	var discovery migrations.Discovery
	var selectedNorm []string
	if len(parsed.positionals) > 0 {
		selectedNorm = make([]string, len(parsed.positionals))
		for i, input := range parsed.positionals {
			selectedNorm[i] = tspath.NormalizePath(flavor.Resolve(opts.Cwd, input))
		}
		discovery, err = migrations.CollectPaths(fs, rootNorm, parsed.positionals, selectedNorm, parsed.dialect)
	} else {
		discovery, err = migrations.Discover(fs, rootNorm, parsed.dialect)
	}
	if err != nil {
		return failCLI(&stderr, err)
	}
	for _, skipped := range discovery.Skipped {
		stderr.WriteString(fmt.Sprintf("Skipped %s migrations: only Postgres, MySQL, SQLite, and SQL Server migrations are checked.\n", system.TerminalSafe(skipped)))
	}
	for _, note := range discovery.Notes {
		stderr.WriteString(note)
		stderr.WriteByte('\n')
	}

	loaded, skippedExternal, err := migrations.LoadMigrations(fs, discovery.Files, rootNorm, selectedNorm)
	if err != nil {
		return failCLI(&stderr, err)
	}
	for _, item := range skippedExternal {
		label := dialectLabels[item.Dialect]
		if item.Dialect == "" {
			label = "Prisma 8"
		}
		stderr.WriteString(fmt.Sprintf(
			"Skipped %d %s migration file(s) that could not be resolved inside the selected roots. Name an external file or its directory explicitly to check it.\n",
			item.Count, label,
		))
	}

	if len(loaded) == 0 && discovery.RecognizedDirectory != "" {
		directory := displayPath(discovery.RecognizedDirectory, opts.Cwd)
		fmt.Fprintf(&stderr, "Warning: No migration files checked. Check the migration layout in %s.\n", system.TerminalSafe(directory))
	}

	if parsed.writeBaseline {
		baselineName := migrations.DefaultBaselineName
		if parsed.hasBaseline {
			baselineName = parsed.baseline
		}
		baselinePath := flavor.Resolve(opts.Cwd, baselineName)
		baselineNorm := tspath.NormalizePath(baselinePath)
		count, writeErr := writeBaselineFile(baselineNorm, loaded)
		if writeErr != nil {
			return failCLI(&stderr, writeErr)
		}
		var stdout strings.Builder
		stdout.WriteString(system.TerminalSafe(fmt.Sprintf("Wrote %d migration file(s) to %s.", count, displayPath(baselinePath, opts.Cwd))))
		stdout.WriteByte('\n')
		return Result{Stdout: stdout.String(), Stderr: stderr.String(), Code: 0}
	}

	var policyReason func(migrations.LoadedMigration) (string, bool)
	if parsed.hasChangedSince {
		changed, gitErr := changedFilesSince(parsed.changedSince, opts.Cwd)
		if gitErr != nil {
			return failCLI(&stderr, gitErr)
		}
		reason := fmt.Sprintf("Migration is unchanged since %s.", parsed.changedSince)
		policyReason = func(m migrations.LoadedMigration) (string, bool) {
			if !changed[canonicalPath(m.Path)] && (m.SourcePath == "" || !changed[canonicalPath(m.SourcePath)]) {
				return reason, true
			}
			return "", false
		}
	} else {
		baselineName := migrations.DefaultBaselineName
		if parsed.hasBaseline {
			baselineName = parsed.baseline
		}
		baselineFile := tspath.NormalizePath(flavor.Resolve(opts.Cwd, baselineName))
		baseline, readErr := migrations.ReadBaseline(fs, baselineFile)
		if readErr != nil {
			return failCLI(&stderr, readErr)
		}
		if baseline != nil {
			policyReason = func(m migrations.LoadedMigration) (string, bool) {
				if baseline[migrations.BaselineKey(baselineFile, m.Path)] != migrations.HashMigration(m.Text) {
					return "", false
				}
				return baselineReason, true
			}
		} else if parsed.hasBaseline {
			return failCLI(&stderr, fmt.Errorf("Migration baseline not found: %s. Create it with --write-baseline.", parsed.baseline))
		} else {
			stderr.WriteString(fmt.Sprintf(
				"All %d migration file(s) are enforced. Run `loadwise rel migrations --write-baseline` to accept the existing ones, or use `--changed-since origin/main` in CI.\n",
				len(loaded),
			))
		}
	}

	rawFindings, notes, err := migrations.CheckMigrations(loaded, policyReason)
	if err != nil {
		return failCLI(&stderr, err)
	}
	for _, note := range notes {
		stderr.WriteString(system.TerminalSafe(note))
		stderr.WriteByte('\n')
	}

	objects := make([]*jsv.Object, 0, len(rawFindings))
	for _, f := range rawFindings {
		obj, convErr := finish.FromRule(f)
		if convErr != nil {
			return failCLI(&stderr, convErr)
		}
		objects = append(objects, obj)
	}

	env := newFinishEnv(opts.Cwd)
	projectRoot := env.FindProjectRoot(opts.Cwd)
	env.AssignSourceIDs(objects, projectRoot)

	impactByRule := data.Get().Rules.Pillars["reliability"].ImpactByRule
	objects = finish.AnnotateImpact(objects, impactByRule)

	if len(parsed.ignore) > 0 {
		ignored := make(map[string]bool, len(parsed.ignore))
		for _, id := range parsed.ignore {
			ignored[id] = true
		}
		filtered := make([]*jsv.Object, 0, len(objects))
		for _, obj := range objects {
			if !ignored[obj.Str("ruleId")] {
				filtered = append(filtered, obj)
			}
		}
		objects = filtered
	}
	if parsed.hasMinImpact {
		objects = finish.FilterMinImpact(objects, parsed.minImpact)
	}
	allFindings := finish.SortByImpactWithinFiles(objects)

	contextual := make([]*jsv.Object, 0)
	enforced := make([]*jsv.Object, 0)
	for _, f := range allFindings {
		if f.Str("contextualReason") != "" {
			contextual = append(contextual, f)
		} else {
			enforced = append(enforced, f)
		}
	}
	shown := enforced
	if parsed.includeContextual {
		shown = allFindings
	}
	result := jsv.NewObject()
	result.Set("scannedFiles", len(loaded))
	result.Set("findings", shown)
	if len(contextual) > 0 {
		result.Set("contextualFindingCount", len(contextual))
	}

	var stdout string
	if parsed.json {
		stdout = jsv.MustStringify(result, 2) + "\n"
	} else {
		stdout = formatText(len(loaded), shown, len(contextual), parsed.includeContextual)
	}
	code := 0
	if len(enforced) > 0 {
		code = 1
	}
	return Result{Stdout: stdout, Stderr: stderr.String(), Code: code}
}
