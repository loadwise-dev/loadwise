package editorsetup

// `loadwise editor setup`: installs the server or extension and configures the chosen editor.

import (
	"context"
	"errors"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const usage = `Usage: loadwise editor setup [--editor <name>] [--vsix <file> | --no-extension]
       loadwise editor doctor [directory] [--workspace <name|path>] [--editor <name>] [--json]

Choose the integration for your editor:
  code, code-insiders, codium       Install the Loadwise VSIX in VS Code, VS Code Insiders or VSCodium
  cursor, windsurf                  Install the VSIX (cursor or grok-build is Grok Build; windsurf or devin is Devin)
  antigravity-ide, trae, qoder      Install the VSIX in Antigravity IDE, Trae or Qoder
  kiro, positron                    Install the VSIX in Kiro or Positron
  nvim, helix, emacs, vim           Set up an editor language client
  jetbrains                        Prepare the JetBrains LSP integration
  zed                              Install the Loadwise Zed extension
  sublime                          Install the Sublime Text LSP client package
  stdio                            Get the command for another LSP client

Setup recognizes supported editor terminals and installed editor launchers.
If several editors are available, choose one in the terminal or pass --editor.
It verifies the matching release download against GitHub's SHA-256 digest.
Use --vsix with a trusted local package to install without downloading.`

const (
	editorCommandTimeout = 15 * time.Second
	uninstallTimeout     = time.Minute
)

func (env *Env) editorCommand(timeout time.Duration, launcher editorLauncher, args ...string) (*exec.Cmd, context.CancelFunc) {
	limited, cancel := context.Background(), context.CancelFunc(func() {})
	if timeout > 0 {
		limited, cancel = context.WithTimeout(limited, timeout)
	}
	child := exec.CommandContext(limited, launcher.executable, append(slices.Clone(launcher.args), args...)...)
	child.Env, child.Dir, child.WaitDelay = editorEnvironment(), env.Cwd, time.Second
	return child, cancel
}

// askEditor is a captured editor command: its output, and false when it failed.
func (env *Env) askEditor(launcher editorLauncher, args ...string) (string, bool) {
	child, cancel := env.editorCommand(editorCommandTimeout, launcher, args...)
	defer cancel()
	output, err := child.Output()
	return string(output), err == nil
}

// runEditorCommand shows the editor's own output.
func (env *Env) runEditorCommand(timeout time.Duration, launcher editorLauncher, args ...string) error {
	child, cancel := env.editorCommand(timeout, launcher, args...)
	defer cancel()
	child.Stdin, child.Stdout, child.Stderr = env.Stdin, env.Stdout, env.Stderr
	return child.Run()
}

var lineBreak = lazyregexp.MustCompile(`\r?\n`)

func (env *Env) releaseTarget(launcher editorLauncher) (string, error) {
	output, succeeded := env.askEditor(launcher, "--version")
	lines := lineBreak.Split(strings.TrimSpace(output), -1)
	arch := strings.TrimSpace(lines[len(lines)-1])
	if !succeeded || (arch != "x64" && arch != "arm64") {
		return "", errors.New(`Cannot determine a supported architecture from "` + launcher.product +
			` --version". Use --vsix <file> with a package matching your editor.`)
	}
	return currentTarget(arch, env.NodePath)
}

func (env *Env) install(launcher editorLauncher, vsix string) error {
	if err := env.runEditorCommand(0, launcher, "--install-extension", vsix); err != nil {
		exit, exited := errors.AsType[*exec.ExitError](err)
		if !exited {
			return err
		}
		status := exit.ProcessState.String()
		if code := exit.ExitCode(); code >= 0 {
			status = strconv.Itoa(code)
		}
		return errors.New(launcher.product + " extension installation failed (" + status + ").")
	}
	env.removeLegacyExtension(launcher)
	return nil
}

// removeLegacyExtension keeps an older local VSIX installed until the replacement is present.
func (env *Env) removeLegacyExtension(launcher editorLauncher) {
	listed, succeeded := env.askEditor(launcher, "--list-extensions")
	listing := strings.TrimSpace(listed)
	if !succeeded || listing == "" {
		env.warn("Could not verify the installed extensions. In the editor's Extensions view, uninstall %s only if %s is installed.",
			legacyExtensionID, extensionID)
		return
	}
	installed := map[string]bool{}
	for _, line := range lineBreak.Split(listing, -1) {
		installed[strings.ToLower(strings.TrimSpace(line))] = true
	}
	if !installed[extensionID] || !installed[strings.ToLower(legacyExtensionID)] {
		return
	}
	if env.runEditorCommand(uninstallTimeout, launcher, "--uninstall-extension", legacyExtensionID) != nil {
		env.warn("Could not remove the old %s extension. Uninstall it from the editor's Extensions view.", legacyExtensionID)
	}
}

var controlWhitespace = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")

func (env *Env) setupWithoutExtension(requested string, given bool) error {
	if !given {
		requested = firstNonEmpty(editorFromTerminal(), "code")
	}
	editor := canonicalEditor(requested)
	switch {
	case isProduct(editor):
		return env.configureTask()
	case editor == "nvim" || editor == "helix" || editor == "emacs" || editor == "stdio":
		return env.configureLanguageClient(editor)
	}
	return errors.New(editor + " has no Loadwise setup using built-in diagnostics. Run loadwise check --watch in its terminal.")
}

func (env *Env) configureTask() error {
	directory := env.Cwd
	// Release the task claim before npm runs, then check for a project install again under the claim.
	file, err := retryEditorWrite(func() (string, error) { return env.setupTask(directory, "", true) })
	if err != nil {
		return err
	}
	if file == "" {
		fallback := env.perUserTaskCli()
		if file, err = retryEditorWrite(func() (string, error) { return env.setupTask(directory, fallback, false) }); err != nil {
			return err
		}
	}
	local := env.projectCli(directory) != ""
	runner, running := "", false
	if !local {
		runner, running = env.workspaceTaskServer(directory)
	}
	env.say("Configured %s.", controlWhitespace.Replace(system.TerminalSafe(file)))
	env.say("Use setup from the folder open in your editor, including when a parent folder is the workspace.")
	env.say("Open the trusted workspace and allow automatic tasks.")
	switch {
	case local:
		env.say("The task uses the project’s local Loadwise CLI.")
	case running:
		env.say("The task uses the Loadwise server installed for your user at %s. To use the project’s own version, run npm i -D loadwise and rerun setup.",
			system.TerminalSafe(runner))
	default:
		env.warn("The task uses the CLI that ran this setup, %s, which stops working if that folder is removed. Run npm i -D loadwise in the project and rerun setup.",
			system.TerminalSafe(env.cliEntry()))
	}
	env.say(`You can also start "Loadwise: watch" from Terminal > Run Task.`)
	return nil
}

// perUserTaskCli: a project without its own install gets the stable per-user server, as the native editors do, rather
// than the CLI that ran setup, which can live in an npx cache that is cleaned at any time. "" means that CLI.
func (env *Env) perUserTaskCli() string {
	server, err := env.ensureServer()
	if err != nil {
		env.warn("Warning: could not install the Loadwise server for your user at %s (%s).",
			system.TerminalSafe(env.serverCli()), system.TerminalSafe(err.Error()))
		return env.cliEntry()
	}
	return server.cli
}

func (env *Env) configureLanguageClient(editor string) error {
	report := func(text string, err error) error {
		if err == nil {
			env.say("%s", text)
		}
		return err
	}
	switch editor {
	case "nvim", "helix", "emacs":
		server, err := env.ensureServer()
		if err != nil {
			return err
		}
		return report(setupNativeEditor(editor, server))
	case "jetbrains":
		return report(env.setupJetBrains())
	case "vim":
		return report(env.setupVim())
	case "zed", "sublime":
		return report(env.setupConfiguredEditor(editor))
	case "stdio":
		// Only the launch details, so a client configuration tool can consume stdout.
		server, err := env.ensureServer()
		if err != nil {
			return err
		}
		args := []any{}
		for _, argument := range server.args() {
			args = append(args, argument)
		}
		return report(stringify(object("command", server.command, "args", args)), nil)
	}
	return errors.New(`Invalid editor "` + editor + `". See loadwise editor --help.`)
}

var setupOptions = []lwconfig.Option{{Name: "editor", Type: "string"}, {Name: "vsix", Type: "string"},
	{Name: "no-extension", Type: "boolean"}, {Name: "help", Type: "boolean", Short: "h"}}

// parseSetup is parseArgs without positionals, which words an unknown option without the hint about them.
func parseSetup(args []string) (*lwconfig.ParsedArgs, error) {
	values, err := lwconfig.ParseArgs(args, setupOptions)
	if err != nil {
		if failure, known := errors.AsType[*lwconfig.Error](err); known {
			failure.Message, _, _ = strings.Cut(failure.Message, ". To specify a positional argument")
		}
		return nil, err
	}
	if len(values.Positionals) > 0 {
		return nil, errors.New("Unexpected argument '" + values.Positionals[0] + "'. This command does not take positional arguments")
	}
	return values, nil
}

// Run is runEditor of setup.ts: `loadwise editor <args>`, returning the exit code.
func (env *Env) Run(args []string) (int, error) {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h")) {
		env.say("%s", usage)
		return 0, nil
	}
	if args[0] == "doctor" {
		return env.runDoctor(args[1:])
	}
	if args[0] != "setup" {
		return 0, errors.New(usage)
	}
	values, err := parseSetup(args[1:])
	if err != nil {
		return 0, err
	}
	if values.Booleans["help"] {
		env.say("%s", usage)
		return 0, nil
	}
	requested, given := values.Strings["editor"]
	vsix, local := values.Strings["vsix"]
	if values.Booleans["no-extension"] {
		if local {
			return 0, errors.New("--no-extension cannot be combined with --vsix.")
		}
		return 0, env.setupWithoutExtension(requested, given)
	}
	if !given {
		if requested, err = env.detectEditor(local); err != nil {
			return 0, err
		}
	}
	editor := canonicalEditor(requested)
	if !isProduct(editor) {
		if local {
			return 0, errors.New("--vsix is available for " + vsixEditorList() + ".")
		}
		return 0, env.configureLanguageClient(editor)
	}
	return 0, env.installExtension(editor, vsix, local)
}

func (env *Env) installExtension(editor, vsix string, local bool) error {
	launcher, err := launcherOf(editor)
	if err != nil {
		return err
	}
	host := env.doctorHost(editor, launcher, env.Cwd)
	// A local VSIX can target an older API than this release. Let the host check its own manifest.
	if host.status != "compatible" && !(local && host.status == "incompatible") {
		return lwconfig.NewUsageError(firstNonEmpty(host.reason, "Cannot verify the editor launcher."))
	}
	if local {
		file := resolve(env.Cwd, vsix)
		if strings.ToLower(filepath.Ext(file)) != ".vsix" || !isFile(file) {
			return errors.New("--vsix must be an existing VSIX file.")
		}
		return env.install(launcher, file)
	}
	target, err := env.releaseTarget(launcher)
	if err != nil {
		return err
	}
	own, err := env.manifest()
	if err != nil {
		return err
	}
	directory, err := os.MkdirTemp("", "loadwise-editor-")
	if err != nil {
		return err
	}
	file := filepath.Join(directory, "loadwise.vsix")
	// Leave unexpected files alone and keep any installation failure as the primary error.
	defer env.cleanDownload(directory, file)
	if err := downloadVsix(releaseClient(), file, own.version, target); err != nil {
		return err
	}
	return env.install(launcher, file)
}

func (env *Env) cleanDownload(directory, file string) {
	err := os.Remove(file)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		if entries, readErr := observed.ReadDir(directory); readErr == nil && len(entries) == 0 {
			err = os.Remove(directory)
		} else {
			err = errors.New("directory not empty")
		}
	}
	if err != nil {
		env.warn("Could not clean up %s (%s).", system.TerminalSafe(directory), system.TerminalSafe(err.Error()))
	}
}
