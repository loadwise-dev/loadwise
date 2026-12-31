package agentcmd

// `loadwise agent init`: the command; what it writes is internal/agentinit.

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/agentinit"
	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const (
	installedSchema = "./node_modules/loadwise/schema/loadwise.config.schema.json"
	publishedSchema = "https://raw.githubusercontent.com/loadwise-dev/loadwise/main/schema/loadwise.config.schema.json"
	initUsage       = "Usage: loadwise agent init [--mode ask|auto] [--hook [block|warn|off]]\n" +
		"       [--edit-hooks off | --no-edit-hooks] [--mcp off | --no-mcp] [--tools gemini,codex,cursor,devin,copilot,cline] [--global]\n" +
		"       loadwise agent init --print-config | --write-config"
)

// Installation is where the launcher and its Node are, which the machine-specific MCP entry names.
type Installation struct{ NodePath, PackageRoot string }

// withDefaultHookMode: `--hook` alone means warn.
func withDefaultHookMode(args []string) []string {
	result := []string{}
	for index, argument := range args {
		result = append(result, argument)
		if argument == "--hook" && (index == len(args)-1 || strings.HasPrefix(args[index+1], "-")) {
			result = append(result, "warn")
		}
	}
	return result
}

// installation is this launcher's Node and package folder.
func installation() Installation {
	nodePath := os.Getenv(nodePathVariable)
	if nodePath == "" {
		nodePath, _ = observed.LookPath("node")
	}
	root := ""
	if PackageRoot != nil {
		root = PackageRoot()
	}
	return Installation{NodePath: nodePath, PackageRoot: root}
}

// RunInit answers `loadwise agent init <args>` and returns the exit code.
func RunInit(args []string, installation Installation, stdout, stderr io.Writer) int {
	say := func(line string) { io.WriteString(stdout, line+"\n") }
	err := runInit(args, installation, say, stderr)
	if err == nil {
		return 0
	}
	var failure agentinit.Failure
	if errors.As(err, &failure) {
		err = commandError{failure.Message, failure.Expected}
	} else if !isExpected(err) {
		err = checkrun.FileError(err)
	}
	return printFailure(err, isExpected(err), stderr)
}

// integrationAction: `--edit-hooks off` and `--mcp off` remove only Loadwise's entries; `--no-edit-hooks` and
// `--no-mcp` leave the files alone.
func integrationAction(parsed *lwconfig.ParsedArgs, name string) (string, error) {
	value, given := parsed.Strings[name]
	if parsed.Booleans["no-"+name] {
		if given {
			return "", usageError("Choose either --" + name + " or --no-" + name + ".")
		}
		return "", nil
	}
	if !given {
		return "on", nil
	}
	if value != "on" && value != "off" {
		return "", usageError("--" + name + " must be on or off.")
	}
	return value, nil
}

func runInit(args []string, installation Installation, say func(string), stderr io.Writer) error {
	parsed, err := lwconfig.ParseArgs(withDefaultHookMode(args), []lwconfig.Option{
		boolean("help", "h"), stringOption("mode"), stringOption("hook"), boolean("print-config", ""),
		boolean("write-config", ""), stringOption("edit-hooks"), stringOption("mcp"), boolean("no-edit-hooks", ""),
		boolean("no-mcp", ""), stringOption("tools"), boolean("global", ""),
	})
	if err != nil {
		return parseFailure(err)
	}
	if parsed.Booleans["help"] {
		say(initUsage)
		return nil
	}
	if len(parsed.Positionals) > 0 {
		return usageError(initUsage)
	}
	directory, err := WorkingDirectory()
	if err != nil {
		return err
	}
	preview, write := parsed.Booleans["print-config"], parsed.Booleans["write-config"]
	if preview || write {
		setupFlag := slices.ContainsFunc([]string{"mode", "hook", "edit-hooks", "mcp", "tools"}, func(name string) bool {
			_, given := parsed.Strings[name]
			return given
		}) || parsed.Booleans["no-edit-hooks"] || parsed.Booleans["no-mcp"] || parsed.Booleans["global"]
		if (preview && write) || setupFlag {
			return usageError("Choose one starter configuration option on its own.")
		}
		return starterConfig(fixhistory.FindProjectRoot(directory), write, say)
	}
	return setUp(parsed, installation, directory, say, stderr)
}

func setUp(parsed *lwconfig.ParsedArgs, installation Installation, directory string, say func(string), stderr io.Writer) error {
	editHooks, err := integrationAction(parsed, "edit-hooks")
	if err != nil {
		return err
	}
	mcp, err := integrationAction(parsed, "mcp")
	if err != nil {
		return err
	}
	var tools []string
	if value, given := parsed.Strings["tools"]; given {
		for tool := range strings.SplitSeq(value, ",") {
			tools = append(tools, strings.TrimSpace(tool))
		}
	}
	if err := agentinit.ValidateTools(tools); err != nil {
		return err
	}
	mode, given := parsed.Strings["mode"]
	if !given {
		mode = "ask"
	}
	written, err := writeInstructions(directory, mode)
	if err != nil {
		return err
	}
	for _, filename := range written {
		say("Wrote " + filename)
	}
	if len(written) == 0 {
		say("AGENTS.md and CLAUDE.md are already up to date.")
	}
	lines, err := agentinit.Integrations(fixhistory.FindProjectRoot(directory), agentinit.Options{
		Hooks: editHooks, MCP: mcp, Tools: tools, Global: parsed.Booleans["global"],
		NodePath: installation.NodePath, PackageRoot: installation.PackageRoot, Warnings: stderr,
	})
	if err != nil {
		return err
	}
	for _, line := range lines {
		say(line)
	}
	if hook, given := parsed.Strings["hook"]; given {
		message, err := agentinit.InstallHook(fixhistory.FindProjectRoot(directory), hook)
		if err != nil {
			return err
		}
		say(message)
	}
	history, err := fixhistory.Enable(directory)
	if err != nil {
		return err
	}
	say("Local review history for future applied fixes: " + history)
	return nil
}

const (
	askPermission  = "- For findings discovered during other work, summarize the proposed changes and ask before editing. An explicit request to fix findings already authorizes work within its stated scope."
	autoPermission = "- During an authorized edit, address relevant findings in the code you are changing. Keep unrelated findings in the report."
)

func writeInstructions(directory, mode string) ([]string, error) {
	permission := autoPermission
	switch mode {
	case "ask":
		permission = askPermission
	case "auto":
	default:
		return nil, usageError("--mode must be ask or auto.")
	}
	return agentinit.WriteInstructions(directory, agentinit.Block(mode, reviewInstructions(permission)))
}

func starterConfig(directory string, write bool, say func(string)) error {
	schema := publishedSchema
	if agentinit.PathExists(filepath.Join(directory, installedSchema)) {
		schema = installedSchema
	}
	starter := jsv.MustStringify(jsv.NewObject(
		jsv.Member{Key: "$schema", Value: schema}, jsv.Member{Key: "rules", Value: jsv.NewObject()}), 2)
	if !write {
		say(starter)
		return nil
	}
	// A new loadwise.config.json would silently take precedence over an existing loadwise.config.jsonc.
	if existing := lwconfig.ProjectConfigFile(directory); existing != "" {
		return usageError(filepath.Base(existing) + " already exists.")
	}
	filename := filepath.Join(directory, lwconfig.ConfigFileName)
	file, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if errors.Is(err, fs.ErrExist) {
		return usageError(lwconfig.ConfigFileName + " already exists.")
	}
	if err != nil {
		return err
	}
	_, err = file.WriteString(starter + "\n")
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	say("Wrote " + filename)
	return nil
}
