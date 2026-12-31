package checkrun

// What a watching process (internal/watch) reads of the commands it reruns: the checks a `perf|rel|a11y --watch`
// command line passes before the watch starts, what each refresh is told, and the editor's signal folder.

import (
	"encoding/json"
	"io/fs"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// WatchCommand is an accepted `loadwise perf|rel|a11y --watch` command line.
type WatchCommand struct {
	// Help is the usage text to print instead of watching, empty otherwise.
	Help      string
	Project   string
	Workspace []string
	Policy    *string
	Schema    *string
	Config    *string
	Ignore    []string
	JSON      bool
}

// CheckUsage is what `loadwise check --help` prints.
func CheckUsage() string { return checkUsage }

// ParseWatchCommand reads the arguments after perf, rel or a11y, in the order source-watch-command.ts rejects them.
func ParseWatchCommand(command string, argv []string) (*WatchCommand, error) {
	rest, baseline, err := lwconfig.ExtractBaselineFlags(argv)
	if err != nil {
		return nil, err
	}
	parsed, err := lwconfig.ParseArgs(rest, standaloneOptionTable(command))
	if err != nil {
		return nil, unknownOptionError(command, err)
	}
	args := &standaloneArgs{command: command, ParsedArgs: parsed, baseline: baseline}
	if parsed.Booleans["help"] {
		return &WatchCommand{Help: standaloneUsage[command]}, nil
	}
	if err := args.checkWatchOptions(); err != nil {
		return nil, err
	}
	_, since := parsed.Strings["changed-since"]
	if staged := parsed.Booleans["staged"]; staged || since {
		if staged && since {
			return nil, usage(stagedAndSince)
		}
		return nil, usage("--staged and --changed-since cannot be combined with explicit files, --watch or --fix.")
	}
	return &WatchCommand{
		Project: args.text("project"), Workspace: parsed.Multiples["workspace"], Policy: args.value("policy"),
		Schema: args.value("schema"), Config: args.value("loadwise-config"), Ignore: parsed.Multiples["ignore"],
		JSON: args.format == "json",
	}, nil
}

// checkWatchOptions is validateWatchOptions of source-options.ts.
func (args *standaloneArgs) checkWatchOptions() error {
	if err := args.checkNamedProject(); err != nil {
		return err
	}
	if !args.failOnAccepted() {
		return usage("--fail-on must be all or contract.")
	}
	if engine, given := args.Strings["engine"]; given && engine != "auto" && engine != "go" {
		return usage("--engine must be auto or go.")
	}
	switch {
	case len(args.Positionals) > 0:
		return usage("--watch requires a project config.")
	case len(args.Multiples["only"]) > 0:
		return usage("--only is only valid with --fix.")
	case args.baselineGiven():
		return usage(baselineWithFix)
	}
	if err := args.checkFixOptions(usage); err != nil {
		return err
	}
	if err := args.resolveFormat(); err != nil {
		return err
	}
	if args.format == "sarif" || args.format == "github" {
		return usage("--format sarif and github cannot be combined with --watch or --fix.")
	}
	if args.Booleans["online"] {
		return usage("--online needs the security checker.")
	}
	return args.checkMinImpact()
}

// CheckSnapshot rejects a --schema file a refresh could not read, before the watch starts.
func CheckSnapshot(filename string) error {
	_, err := readSnapshot(filename)
	return err
}

// WatchScanInput is what a refresh of `perf|rel|a11y --watch` reads on standard input.
func WatchScanInput(config string, requiredSettings *string, keepsPreviousSettings bool,
	previous *lwconfig.PreviousConfig) ([]byte, error) {
	return json.Marshal(watchScan{Config: config, RequiredSettings: requiredSettings,
		KeepsPreviousSettings: keepsPreviousSettings, PreviousSettings: previous})
}

// WatchScanVariable marks a refresh of `perf|rel|a11y --watch`.
const WatchScanVariable = watchScanVariable

// BaselineFile is the baseline file a command line option names, for the folder checked and the current one.
func BaselineFile(option lwconfig.BaselineFlag, directory, cwd string) string {
	name := filepath.Join(directory, defaultBaselineFileName)
	if option.File != nil {
		name = *option.File
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(cwd, name)
	}
	return filepath.Clean(name)
}

// EditorSignalDirectory is the private temp folder an editor watch of root registers in.
func EditorSignalDirectory(root string, getenv func(string) string) (string, bool) {
	return (&Context{Getenv: getenv}).signalDirectory(root)
}

// PrivateDirectory reports whether the signal folder is the user's alone.
func PrivateDirectory(info fs.FileInfo) bool { return info.IsDir() && privateDirectory(info) }
