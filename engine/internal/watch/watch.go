// Package watch is `loadwise check --watch` and `loadwise perf|rel|a11y --watch`: it reruns the command after every
// change, each time as a fresh scan in a child process of the engine, so a refresh reports what a new run would.
package watch

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Options are what the command line runs in.
type Options struct {
	// Argv is the `loadwise` command line, without node and the script.
	Argv []string
	Cwd  string
	// Engine is the binary each scan starts.
	Engine string
	Getenv func(string) string
	Stdout *os.File
	Stderr *os.File
}

var watchedCheckers = []string{"perf", "rel", "a11y"}

// Run watches until it is stopped and returns the exit code. An error means the watch never started.
func Run(options Options) (int, error) {
	if options.Getenv == nil {
		options.Getenv = os.Getenv
	}
	args, err := lwconfig.Preprocess(options.Argv, options.Getenv)
	if err != nil {
		return 0, err
	}
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	if slices.Contains(watchedCheckers, command) {
		return runSource(options, command, args[1:])
	}
	// `loadwise --watch` is `loadwise check --watch`.
	if check, err := lwconfig.CheckArguments(options.Argv, options.Cwd, options.Getenv); err == nil &&
		lwconfig.HelpRequested(check, options.Getenv) {
		fmt.Fprintln(options.Stdout, checkrun.CheckUsage())
		return 0, nil
	}
	return runCheck(options)
}

// scanArguments drops --watch before the end-of-options separator, so a literal --watch after -- is preserved.
func scanArguments(args []string) []string {
	end := slices.Index(args, "--")
	kept := []string{}
	for index, argument := range args {
		if argument != "--watch" || (end >= 0 && index > end) {
			kept = append(kept, argument)
		}
	}
	return kept
}

func note(writer io.Writer, lines ...string) {
	for _, line := range lines {
		fmt.Fprintln(writer, system.StderrSafe(line))
	}
}

func runCheck(options Options) (int, error) {
	parsed, err := lwconfig.ParseCommandLine(options.Argv, options.Cwd, options.Getenv)
	if err != nil {
		return 0, err
	}
	note(options.Stderr, parsed.Notes...)
	settings := newWatchConfig(parsed.Directory, parsed.Values.Config, options)
	mayUseCoveringConfig := len(parsed.Values.Workspace) == 0 &&
		((parsed.Values.Only == nil && parsed.Values.Skip == nil) ||
			slices.ContainsFunc(parsed.Selected, func(name string) bool { return name != "maint" }))
	dependencies := slices.Clone(settings.files)
	if baseline := parsed.Baseline.Baseline; baseline != nil {
		dependencies = append(dependencies, checkrun.BaselineFile(*baseline, parsed.Directory, options.Cwd))
	}
	inherited := settings.dependencies
	if mayUseCoveringConfig {
		inherited = settings.dependenciesForCheck
	}
	format := parsed.Format
	if format != formatJSON && format != formatEditor {
		format = formatText
	}
	// `cli` reads every command line that is a check, with its global options in place.
	return runSession(options, session{
		directory: parsed.Directory, format: format, dependencyFiles: dependencies, inherited: inherited,
		arguments: append([]string{"cli"}, scanArguments(options.Argv)...),
	})
}

// runSource is source-watch-command.ts and source-watch.ts.
func runSource(options Options, command string, args []string) (int, error) {
	parsed, err := checkrun.ParseWatchCommand(command, args)
	if err != nil {
		return 0, err
	}
	if parsed.Help != "" {
		fmt.Fprintln(options.Stdout, parsed.Help)
		return 0, nil
	}
	resolve := func(name string) string { return resolvePath(options.Cwd, name) }
	if parsed.Schema != nil {
		if err := checkrun.CheckSnapshot(resolve(*parsed.Schema)); err != nil {
			return 0, err
		}
	}
	project := parsed.Project
	if project == "" {
		project = "."
	}
	notes, err := workspace.RequireOneProject(options.Cwd, project, parsed.Workspace)
	note(options.Stderr, notes...)
	if err != nil {
		return 0, discoveryError(err)
	}
	config, err := workspace.ResolveProjectConfig(options.Cwd, project)
	if err != nil {
		return 0, discoveryError(err)
	}
	directory := filepath.Dir(config)
	settings, err := lwconfig.LoadSourceSettings(directory, parsed.Config, parsed.Ignore, options.Getenv)
	if err != nil {
		return 0, err
	}
	note(options.Stderr, settings.Notes...)
	policyFile, err := readPolicy(options, parsed.Policy, settings)
	if err != nil {
		return 0, err
	}
	if options.Getenv("LOADWISE_EDITOR_SCAN") == "1" && options.Getenv("LOADWISE_EDITOR_WATCH_EVENTS") == "1" {
		// An older language server expects one report for every checker; it rescans by itself when this exits.
		return 0, lwconfig.NewError("This Loadwise version has no editor watcher. Rescanning after each change instead.")
	}
	return runSession(options, sourceSession(options, parsed, settings, config, policyFile))
}

func sourceSession(options Options, parsed *checkrun.WatchCommand, settings *lwconfig.Settings,
	config, policyFile string) session {
	directory := filepath.Dir(config)
	settingsFile := settings.Filename
	if settingsFile == "" {
		settingsFile = filepath.Join(directory, lwconfig.ConfigFileName)
	}
	required := parsed.Config
	if settingsFile == policyFile {
		required = &settingsFile
	}
	watched := newWatchConfig(directory, required, options)
	dependencies := slices.Clone(watched.files)
	for _, file := range []string{policyFile, config} {
		if file != "" {
			dependencies = append(dependencies, file)
		}
	}
	if parsed.Schema != nil {
		dependencies = append(dependencies, resolvePath(options.Cwd, *parsed.Schema))
	}
	format := formatText
	if parsed.JSON {
		format = formatJSON
	}
	return session{
		directory: watchedRoot(directory, options.Getenv), format: format, dependencyFiles: dependencies,
		// Extended configs can live in node_modules or outside the repository, where the folder watch does not look.
		// The scan reports what is wrong with a config, and the folder watch sees its repair.
		inherited: func() ([]string, error) {
			files, err := watched.dependencies()
			if err != nil {
				return nil, err
			}
			_, extended, err := readTsconfig(config)
			return append(files, extended...), err
		},
		arguments:   append([]string{"checker"}, scanArguments(options.Argv)...),
		scanner:     true,
		environment: []string{checkrun.WatchScanVariable + "=1"},
		input: func() ([]byte, error) {
			previous, err := watched.previous.Previous()
			if err != nil {
				return nil, err
			}
			return checkrun.WatchScanInput(config, required, settingsFile != policyFile, previous)
		},
	}
}

// readPolicy is sourcePolicy: an unreadable policy stops the watch before it starts. It returns the file the policy
// is in, "" without one.
func readPolicy(options Options, explicit *string, settings *lwconfig.Settings) (string, error) {
	if explicit == nil && settings.Performance != nil && settings.Filename != "" {
		filename := settings.Filename
		loaded, err := lwconfig.LoadConfig(options.Cwd, &filename, options.Cwd, options.Getenv)
		if err == nil && loaded != nil {
			section, _ := loaded.Config.Get("performance")
			_, err = lwconfig.ValidateQueryPolicy(section)
		}
		if err != nil {
			return "", lwconfig.NewError("Cannot load the \"performance\" section of " + filename + ": " + err.Error())
		}
		return filename, nil
	}
	if explicit == nil {
		return "", nil
	}
	filename := resolvePath(options.Cwd, *explicit)
	_, err := lwconfig.LoadQueryPolicy(filename)
	return filename, err
}

// usageFailures start the discovery failures the CLI counts as the command line's mistake.
var usageFailures = []string{"Project config does not exist:", "No tsconfig.json or jsconfig.json in",
	"--workspace needs", "--workspace found", "--watch needs"}

func discoveryError(err error) error {
	message := err.Error()
	if slices.ContainsFunc(usageFailures, func(prefix string) bool { return strings.HasPrefix(message, prefix) }) {
		return lwconfig.NewUsageError(message)
	}
	var failure *lwconfig.Error
	if errors.As(err, &failure) {
		return failure
	}
	return lwconfig.NewError(message)
}

func resolvePath(cwd, name string) string {
	if !filepath.IsAbs(name) {
		name = filepath.Join(cwd, name)
	}
	return filepath.Clean(name)
}

// findRepositoryRoot is the nearest folder above start holding .git, else start.
func findRepositoryRoot(start string) string {
	for directory := start; ; directory = filepath.Dir(directory) {
		if _, err := observed.Stat(filepath.Join(directory, ".git")); err == nil || errors.Is(err, fs.ErrPermission) {
			return directory
		}
		if filepath.Dir(directory) == directory {
			return start
		}
	}
}

// watchedRoot is the whole repository, since imports reach sibling packages. A repository at the home folder
// (dotfiles) would be far more than the project.
func watchedRoot(project string, getenv func(string) string) string {
	root := findRepositoryRoot(project)
	if home := homeDirectory(getenv); home != "" && system.FileKey(root) == system.FileKey(home) {
		return project
	}
	return root
}

// homeDirectory is os.homedir() of Node.
func homeDirectory(getenv func(string) string) string {
	name := "HOME"
	if isWindows {
		name = "USERPROFILE"
	}
	if home := getenv(name); home != "" {
		return filepath.Clean(home)
	}
	home, _ := os.UserHomeDir()
	return home
}
