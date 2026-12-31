package main

// The commands that only tell about Loadwise: --help, --version, explain, completion, report-fp and the old names of
// commands. `info` takes a whole `loadwise` command line; the others take what follows their name.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/clihelp"
	"github.com/loadwise-dev/loadwise/engine/internal/completion"
	"github.com/loadwise-dev/loadwise/engine/internal/crashreport"
	"github.com/loadwise-dev/loadwise/engine/internal/explain"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/reportfp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	nodeVersionVariable  = "LOADWISE_NODE_VERSION"
	removedEditorMessage = "`loadwise perf editor` was removed. Use the language server, `loadwise lsp`, in your editor."
	sentCrashReportNote  = "Sent a crash report with Loadwise diagnostic metadata."
	// launcherRequestVariable is the one checkrun.LauncherRequest writes to.
	launcherRequestVariable = "LOADWISE_LAUNCHER_REQUEST"
)

func init() {
	registerCommand("info", func(args []string) int { return runInformation(args) })
	for _, name := range []string{"explain", "completion", "report-fp"} {
		registerCommand(name, func(args []string) int { return runInformation(append([]string{name}, args...)) })
	}
}

type packageInfo struct {
	Version  string `json:"version"`
	Homepage string `json:"homepage"`
}

func readPackageInfo() (packageInfo, error) {
	var info packageInfo
	content, err := observed.ReadFile(filepath.Join(packageRoot(), "package.json"))
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(content, &info)
}

// nodePlatform is process.platform.
func nodePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// renamedCommand is the command behind `perf migrations` and `perf contracts`, with the arguments that follow it.
func renamedCommand(argv []string) (run func([]string), rest []string, note string) {
	words := []int{}
	for index := 0; index < len(argv) && len(words) < 2; index++ {
		switch argument := argv[index]; {
		case argument == "--concurrency":
			index++
		case strings.HasPrefix(argument, "--concurrency="), argument == "--report-crashes" && len(words) == 0:
		default:
			words = append(words, index)
		}
	}
	if len(words) < 2 || argv[words[0]] != "perf" {
		return nil, nil, ""
	}
	name := argv[words[1]]
	switch name {
	case "migrations":
		run = runMigrations
	case "contracts":
		run = runContracts
	default:
		return nil, nil, ""
	}
	for index, argument := range argv {
		if !slices.Contains(words, index) {
			rest = append(rest, argument)
		}
	}
	return run, rest, "Note: `loadwise perf " + name + "` is now `loadwise rel " + name + "`.\n"
}

func runInformation(argv []string) int {
	args, err := lwconfig.Preprocess(argv, os.Getenv)
	if err != nil {
		endCommand(nil, argv, standaloneFailure(err))
	}
	if run, rest, note := renamedCommand(argv); run != nil {
		writeStderr(note)
		run(rest)
		return 0
	}
	result, open := informationResult(args, argv)
	if open != "" {
		writeReport(result.Stdout)
		openIssuePage(open)
		result.Stdout = ""
	}
	endCommand(nil, args, result)
	return result.Code
}

// informationResult runs the command args name; open is an address to show in the browser once it has printed.
func informationResult(args, argv []string) (result commandResult, open string) {
	defer func() {
		if panicked := recover(); panicked != nil {
			plan.DebugDetails(os.Getenv)
			result, open = failedInformation(fmt.Errorf("%v", panicked), args, argv), ""
		}
	}()
	stdout, open, err := informationOutput(args)
	if err != nil {
		return failedInformation(err, args, argv), ""
	}
	return commandResult{Stdout: stdout}, open
}

// failedInformation words a failure as bin/loadwise.ts does, and sends the report of an unexpected one when the run
// opted in.
func failedInformation(failure error, args, argv []string) commandResult {
	result := standaloneFailure(failure)
	stderr, unexpected := strings.CutSuffix(result.Stderr, checkrun.UnexpectedErrorNote+"\n")
	if !unexpected || !checkrun.ReportsCrashes(argv, os.Getenv) {
		return result
	}
	result.Stderr = stderr
	// A launcher knows the user's destination and sends the report itself.
	if os.Getenv(launcherRequestVariable) != "" {
		checkrun.LauncherRequest{CrashReport: true}.Send(os.Getenv)
		return result
	}
	if sendCrashReport(args) {
		result.Stderr += text.TerminalSafe(sentCrashReportNote) + "\n"
	}
	return result
}

func sendCrashReport(args []string) bool {
	command := ""
	if len(args) > 0 && slices.Contains(lwconfig.RecognizedCommands(), args[0]) {
		command = args[0]
	}
	info, err := readPackageInfo()
	if err != nil {
		return false
	}
	return crashreport.Send(crashreport.Run{Command: command, Version: info.Version,
		NodeVersion: os.Getenv(nodeVersionVariable), Platform: nodePlatform()}, os.Getenv)
}

func informationOutput(args []string) (stdout, open string, err error) {
	command, rest := "", []string{}
	if len(args) > 0 {
		command, rest = args[0], args[1:]
	}
	switch command {
	case "explain":
		stdout, err = explain.Run(rest)
		return stdout, "", err
	case "completion":
		stdout, err = completion.Run(rest)
		return stdout, "", err
	case "perf":
		if len(rest) > 0 && rest[0] == "editor" {
			return "", "", lwconfig.NewUsageError(removedEditorMessage)
		}
	}
	info, err := readPackageInfo()
	if err != nil {
		return "", "", err
	}
	switch command {
	case "--version", "-v":
		if len(rest) > 0 {
			return "", "", errors.New("Usage: loadwise --version")
		}
		return info.Version + "\n", "", nil
	case "--help", "-h":
		return clihelp.Root(info.Homepage) + "\n", "", nil
	case "report-fp":
		result, err := reportfp.Run(rest, reportfp.Environment{Version: info.Version,
			NodeVersion: os.Getenv(nodeVersionVariable), Platform: nodePlatform()})
		return result.Stdout, result.Open, err
	}
	return "", "", errors.New("The scan engine does not run loadwise " + strings.Join(args, " ") + ".")
}

// openIssuePage starts the user's browser, which gets no connection strings of this environment.
func openIssuePage(url string) {
	kept := system.ChildEnvironment(nil)
	for _, entry := range os.Environ() {
		if name, _, found := strings.Cut(entry, "="); found && name != "" && !kept.Has(name) {
			_ = os.Unsetenv(name)
		}
	}
	err := checkrun.OpenInBrowser(url)
	if err == nil {
		return
	}
	message := err.Error()
	if failure, ok := errors.AsType[*fs.PathError](err); ok && errors.Is(err, fs.ErrNotExist) {
		message = "spawn " + failure.Path + " ENOENT"
	}
	writeStderr("Could not open browser: " + message + "\n")
}
