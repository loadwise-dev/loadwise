package editorsetup

// `loadwise editor doctor`: reports the state of the config, the runtime, the workspace and the editor.

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	doctorUsage  = "Usage: loadwise editor doctor [directory] [--workspace <name|path>] [--editor <name>] [--json]"
	taskRepair   = "Review .vscode/tasks.json, then run loadwise editor setup --no-extension from the workspace root."
	maxTaskBytes = 1024 * 1024
)

var doctorOptions = []lwconfig.Option{{Name: "editor", Type: "string"}, {Name: "workspace", Type: "string", Multiple: true},
	{Name: "json", Type: "boolean"}, {Name: "help", Type: "boolean", Short: "h"}}

// stringify is JSON.stringify(value, null, 2).
func stringify(value jsv.Value) string { return jsv.MustStringify(value, 2) }

// displayPath is nil for no file, and never names a place outside the project.
func displayPath(root, filename string) any {
	if filename == "" {
		return nil
	}
	relative, err := filepath.Rel(root, filename)
	relative = filepath.ToSlash(relative)
	if err != nil || relative == ".." || strings.HasPrefix(relative, "../") {
		return "(outside project)"
	}
	if relative == "." {
		return ""
	}
	return relative
}

// within is projectPathWithin: the resolved path of filename when it stays inside root.
func within(root, filename string) (string, bool) {
	resolvedRoot, err := realpath(root)
	if err != nil {
		return "", false
	}
	resolved, err := realpath(filename)
	if err != nil || !system.IsPathInsideOrEqual(resolvedRoot, resolved) {
		return "", false
	}
	return resolved, true
}

func configStatus(directory string) *jsv.Object {
	none := func() *jsv.Object { return object("file", nil, "checkers", nil) }
	filename := lwconfig.ProjectConfigFile(directory)
	if filename == "" {
		return none()
	}
	if resolved, inside := within(directory, filename); !inside || !isFile(resolved) {
		return none()
	}
	// The editor's rule applies: an inherited config must stay in the project.
	loaded, err := lwconfig.LoadConfig(directory, nil, directory, func(string) string { return "1" })
	if err != nil || loaded == nil {
		failed := none()
		failed.Set("reason", "Loadwise configuration could not be read. Run check for details.")
		return failed
	}
	var checkers any
	if value, listed := loaded.Config.Get("checkers"); listed {
		checkers = value
	}
	if names, isList := checkers.([]string); isList {
		items := make([]any, len(names))
		for index, name := range names {
			items[index] = name
		}
		checkers = items
	}
	return object("file", displayPath(directory, filename), "checkers", checkers)
}

type workspaceReport struct {
	list   []any
	reason string
}

func (env *Env) workspaceStatus(directory string, selectors []string) (workspaceReport, error) {
	found, err := workspace.DoctorWorkspaces(env.Cwd, directory, selectors)
	if errors.Is(err, workspace.ErrSelector) {
		return workspaceReport{}, errors.New("Invalid --workspace selector. Use a workspace package name or path within the project.")
	}
	if err != nil {
		return workspaceReport{list: []any{}, reason: "Workspace configuration could not be read. Check the workspace manifests for errors."}, nil
	}
	report := workspaceReport{list: []any{}}
	for _, member := range found {
		report.list = append(report.list, object("name", member.Name, "location", displayPath(directory, member.Directory.Directory),
			"project", displayPath(directory, member.Config)))
	}
	return report, nil
}

func statusObject(status, version, reason string) *jsv.Object {
	built := object("status", status)
	setIfPresent(built, "version", version)
	setIfPresent(built, "reason", reason)
	return built
}

func (env *Env) nodeStatus(directories []string) *jsv.Object {
	own, _ := env.manifest()
	required := own.nodeRange
	binary := "node"
	if runtime.GOOS == "windows" {
		binary = "node.exe"
	}
	candidate := ""
	for _, directory := range directories {
		if file := filepath.Join(directory, binary); accessibleFile(file, true) {
			candidate = file
			break
		}
	}
	if candidate == "" {
		return statusObject("missing", "", "Workspace tasks need node on PATH. Add the Node.js bin directory to PATH and restart the editor.")
	}
	// A different PATH entry may be a project-supplied command. Never launch it to probe its version.
	if info, err := observed.Stat(candidate); err == nil {
		if info.Size() == 0 {
			return statusObject("invalid", "", "The first node on PATH is empty. Repair the Node.js installation.")
		}
		found, foundErr := realpath(candidate)
		running, runningErr := realpath(env.NodePath)
		if foundErr == nil && runningErr == nil && system.FileKey(found) == system.FileKey(running) {
			// engines.node is a lower bound.
			if atLeast, valid := semverValid(strings.TrimPrefix(required, ">=")); valid && semverCompare(env.NodeVersion, atLeast) >= 0 {
				return statusObject("available", env.NodeVersion, "")
			}
			return statusObject("incompatible", env.NodeVersion, "Install Node.js "+required+" and restart the editor.")
		}
	}
	return statusObject("unverified", "", "Check the first node on PATH in your editor. Tasks require Node.js "+required+".")
}

// hasNpm matches setup's npm search without running a command from the workspace.
func (env *Env) hasNpm(directories []string) bool {
	current := absoluteSetting("npm_execpath")
	if current != "" && filepath.Base(current) == "npm-cli.js" && accessibleFile(current, false) {
		return true
	}
	if runtime.GOOS != "windows" {
		for _, directory := range directories {
			if accessibleFile(filepath.Join(directory, "npm"), true) {
				return true
			}
		}
		return false
	}
	for _, directory := range append([]string{filepath.Dir(env.NodePath)}, directories...) {
		if accessibleFile(filepath.Join(directory, "node_modules", "npm", "bin", "npm-cli.js"), false) {
			return true
		}
	}
	return false
}

func (env *Env) runtimeStatus(directory string) (nodePath, npm, server *jsv.Object) {
	// The watch task starts in the workspace. npm runs in a fresh staging directory, so only absolute PATH entries can
	// reliably identify its installation before setup.
	taskPaths := []string{}
	for _, entry := range pathEntries() {
		if entry != "" || runtime.GOOS != "windows" {
			taskPaths = append(taskPaths, resolve(directory, entry))
		}
	}
	npm = statusObject("available", "", "")
	if !env.hasNpm(absolutePathEntries()) {
		npm = statusObject("missing", "", "Install npm alongside Node.js and add its absolute bin directory to PATH.")
	}
	status := env.statusOfServer(env.serverDestination())
	return env.nodeStatus(taskPaths), npm, statusObject(status.status, status.version, status.reason)
}

func (env *Env) taskStatus(directory string) *jsv.Object {
	folder := filepath.Join(directory, ".vscode")
	file := filepath.Join(folder, "tasks.json")
	if isLink(folder) {
		return statusObject("unverified", "", "The .vscode folder is linked. Check the task in the editor.")
	}
	unreadable := statusObject("unverified", "", "Could not read the workspace task. "+taskRepair)
	info, err := observed.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return statusObject("absent", "", "")
	}
	if err != nil {
		return unreadable
	}
	if !info.Mode().IsRegular() || fixwrite.HardLinkCount(file, info) != 1 {
		return statusObject("unverified", "", "Use a regular, unlinked .vscode/tasks.json for automatic setup.")
	}
	source, ok, err := fixwrite.ReadBoundedText(file, maxTaskBytes)
	if err != nil {
		return unreadable
	}
	if !ok {
		return statusObject("unverified", "", "Check .vscode/tasks.json manually. Doctor reads UTF-8 files up to 1 MiB.")
	}
	invalid := statusObject("invalid", "", "Fix the JSONC object and tasks array in .vscode/tasks.json.")
	root := parseJsonc(source)
	if len(propertiesNamed(root, "tasks")) > 1 {
		return statusObject("invalid", "", "Keep only one tasks array in .vscode/tasks.json.")
	}
	if root == nil {
		return invalid
	}
	config, ok := root.value.(*jsv.Object)
	if !ok {
		return invalid
	}
	entries, isArray := config.Array("tasks")
	if config.Has("tasks") && !isArray {
		return invalid
	}
	tasks := []any{}
	for _, entry := range entries {
		if labelled(entry) {
			tasks = append(tasks, entry)
		}
	}
	if len(tasks) == 0 {
		return statusObject("absent", "", "")
	}
	if len(tasks) > 1 {
		return statusObject("duplicate", "", "Keep only one Loadwise: watch task in .vscode/tasks.json.")
	}
	cli, ok := env.configuredTaskCli(directory, config.Str("version"), tasks[0])
	if !ok {
		return object("status", "unverified", "watchTask", true, "reason", "The watch task is customized or its CLI is unavailable. "+taskRepair)
	}
	own, _ := env.manifest()
	if version, installed := env.serverVersionOf(cli); installed && semverCompare(version, own.version) < 0 {
		return statusObject("outdated", version, "The task uses an older per-user server. "+taskRepair)
	}
	return statusObject("configured", "", "")
}

// listenerStatus: registration files can outlive an editor. An active probe would delete them and trigger a rescan.
func (env *Env) listenerStatus(directory string, configured bool) *jsv.Object {
	signals, ok := env.SignalDirectory(directory)
	if !ok {
		return statusObject("unknown", "", "Check access to the temporary folder and restart the integration.")
	}
	if len(env.RegisteredSignals(signals)) > 0 {
		return statusObject("registered", "", "A refresh listener is registered for this folder. Liveness was not tested.")
	}
	action := "Open the project and a supported file in the editor, then check the Loadwise output."
	if configured {
		action = "Start Loadwise: watch from Terminal > Run Task if you use task diagnostics."
	}
	return statusObject("inactive", "", "No refresh listener found for this exact folder. "+action)
}

// extensionStatus reads `--list-extensions --show-versions`.
func extensionStatus(output, expected string) (status, version, reason string) {
	lines := lineBreak.Split(output, -1)
	installed := func(id string) string {
		prefix := strings.ToLower(id) + "@"
		for _, line := range lines {
			if strings.HasPrefix(strings.ToLower(line), prefix) {
				valid, _ := semverValid(line[len(prefix):])
				return valid
			}
		}
		return ""
	}
	version = installed(extensionID)
	if installed(legacyExtensionID) != "" {
		if version != "" {
			return "legacy", version, "The old " + legacyExtensionID + " extension is also installed and reports every finding twice. Run loadwise editor setup again, or uninstall " + legacyExtensionID + "."
		}
		return "legacy", "", "Only the old " + legacyExtensionID + " extension is installed. Run loadwise editor setup again to replace it with " + extensionID + ", or uninstall " + legacyExtensionID + "."
	}
	switch {
	case version == "":
		return "missing", "", "Loadwise was not found in this profile. For extension diagnostics, run loadwise editor setup --editor <name>."
	case semverCompare(version, expected) == 0:
		return "matching", version, ""
	case semverCompare(version, expected) > 0:
		return "mismatch", version, "The extension is newer. Update the Loadwise CLI used by this project."
	}
	return "mismatch", version, "The extension is older. Rerun loadwise editor setup and reload the editor."
}

var languageClients = map[string]string{
	"nvim":      "Open a source file and run :checkhealth vim.lsp.",
	"vim":       "Open a source file and check :LspStatus in vim-lsp.",
	"helix":     "Check hx --health typescript.",
	"emacs":     "Open a source file and run M-x loadwise-eglot.",
	"jetbrains": "Import the Loadwise template into LSP4IJ and check LSP Consoles.",
	"sublime":   "Check that LSP and LSP-loadwise are enabled.",
	"zed":       "Check the Loadwise extension and language server logs.",
	"stdio":     "Check that the client uses the command and arguments from loadwise editor setup --editor stdio.",
}

type editorReport struct {
	editor, status, version, reason string
	host                            *hostStatus
}

func (report editorReport) object() *jsv.Object {
	built := jsv.NewObject()
	setIfPresent(built, "editor", report.editor)
	if report.host != nil {
		built.Set("host", report.host.report())
	}
	built.Set("status", report.status)
	setIfPresent(built, "version", report.version)
	setIfPresent(built, "reason", report.reason)
	return built
}

func (env *Env) editorStatus(requested, directory string, serverAvailable bool) (editorReport, error) {
	if requested == "" {
		return editorReport{status: "not-requested"}, nil
	}
	editor := canonicalEditor(requested)
	if !isProduct(editor) {
		hint, known := languageClients[editor]
		if !known {
			return editorReport{}, errors.New("Choose one of the VSIX editors or language clients listed in loadwise editor --help.")
		}
		if serverAvailable {
			return editorReport{editor: editor, status: "server-available", reason: "Client activation was not tested. " + hint}, nil
		}
		return editorReport{editor: editor, status: "check-server",
			reason: "For a managed server, run loadwise editor setup --editor " + editor + ". " + hint}, nil
	}
	report := editorReport{editor: editor, status: "unavailable",
		reason: "The local editor CLI could not list installed extensions. Check the " + editor + " installation and its bin directory on PATH."}
	launcher, err := launcherOf(editor)
	if err != nil {
		return report, nil
	}
	host := env.doctorHost(editor, launcher, directory)
	report.host = &host
	if host.status != "compatible" && host.status != "incompatible" {
		report.reason = "Extension listing skipped because the launcher could not be verified."
		return report, nil
	}
	output, succeeded := env.askEditor(launcher, "--list-extensions", "--show-versions")
	own, err := env.manifest()
	if !succeeded || err != nil {
		return report, nil
	}
	report.status, report.version, report.reason = extensionStatus(output, own.version)
	return report, nil
}

var reportLineBreaks = strings.NewReplacer("\r", `\r`, "\n", `\n`, "\u2028", `\u2028`, "\u2029", `\u2029`)

func diagnosticLine(label string, check *jsv.Object) string {
	parts := []string{}
	for _, key := range []string{"status", "version", "reason"} {
		if value := check.Str(key); value != "" {
			parts = append(parts, value)
		}
	}
	return label + "  " + strings.Join(parts, "  ")
}

func textOr(value any, fallback string) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

func (env *Env) runDoctor(args []string) (int, error) {
	values, err := lwconfig.ParseArgs(args, doctorOptions)
	if err != nil {
		return 0, err
	}
	if values.Booleans["help"] {
		env.say("%s", doctorUsage)
		return 0, nil
	}
	if len(values.Positionals) > 1 {
		return 0, errors.New(doctorUsage)
	}
	argument := "."
	if len(values.Positionals) == 1 {
		argument = values.Positionals[0]
	}
	directory := resolve(env.Cwd, argument)
	if !isDirectory(directory) {
		return 0, errors.New("Expected a project directory.")
	}
	own, err := env.manifest()
	if err != nil {
		return 0, err
	}
	var project any
	for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
		candidate := filepath.Join(directory, name)
		if resolved, inside := within(directory, candidate); inside && isFile(resolved) {
			project = displayPath(directory, candidate)
			break
		}
	}
	workspaces, err := env.workspaceStatus(directory, values.Multiples["workspace"])
	if err != nil {
		return 0, err
	}
	nodePath, npm, server := env.runtimeStatus(directory)
	requested := values.Strings["editor"]
	editor, err := env.editorStatus(requested, directory, server.Str("status") == "available")
	if err != nil {
		return 0, err
	}
	extensionChecked := editor.status != "not-requested" && editor.status != "unavailable"
	extensionInstalled := editor.status == "legacy" || editor.status == "matching" || editor.status == "mismatch"

	report := object("loadwise", own.version, "node", env.NodeVersion, "project", project)
	advice := ""
	hasProject := project != nil
	for _, member := range workspaces.list {
		hasProject = hasProject || member.(*jsv.Object).Get("project") != nil
	}
	if !hasProject {
		advice = "For project-aware JS/TS checks, open the folder with tsconfig.json or jsconfig.json, or add one covering your sources."
		report.Set("projectAdvice", advice)
	}
	config := configStatus(directory)
	report.Set("config", config)
	report.Set("workspaces", workspaces.list)
	setIfPresent(report, "workspaceReason", workspaces.reason)
	report.Set("nodePath", nodePath)
	report.Set("npm", npm)
	report.Set("server", server)

	task := env.taskStatus(directory)
	configured := task.Str("status") == "configured" || task.Str("status") == "outdated"
	watchTask := configured || task.Str("status") == "duplicate" || task.Has("watchTask")
	listener := env.listenerStatus(directory, configured)
	conflict := ""
	if watchTask && !extensionChecked {
		conflict = "Extension status unknown. Check the Extensions view or run loadwise editor doctor --editor <name> to check for duplicate diagnostics."
	}
	if watchTask && extensionChecked && extensionInstalled {
		conflict = "A Loadwise: watch task may run alongside the extension. If diagnostics repeat, stop the watch task or disable the extension for this workspace."
	}
	report.Set("task", task)
	report.Set("listener", listener)
	setIfPresent(report, "conflict", conflict)
	editorObject := editor.object()
	report.Set("editor", editorObject)
	selection := ""
	if terminal := identifiedTerminal(); requested != "" && terminal != "" && terminal != canonicalEditor(requested) {
		selection = "This terminal suggests " + terminal + ". To inspect that editor, rerun with --editor " + terminal + "."
	}
	setIfPresent(report, "selectionAdvice", selection)

	if values.Booleans["json"] {
		env.say("%s", stringify(report))
		return 0, nil
	}
	lines := []string{
		"Loadwise " + own.version + " on Node.js " + env.NodeVersion,
		diagnosticLine("Node.js on PATH", nodePath),
		diagnosticLine("npm", npm),
		"Project config  " + textOr(project, "none at the project root"),
	}
	if advice != "" {
		lines = append(lines, advice)
	}
	checkers := "defaults"
	if list, listed := config.Get("checkers").([]any); listed {
		names := make([]string, len(list))
		for index, name := range list {
			names[index] = textOr(name, "")
		}
		checkers = strings.Join(names, ", ")
	}
	lines = append(lines, "Loadwise config  "+textOr(config.Get("file"), firstNonEmpty(config.Str("reason"), "defaults")),
		"Checkers  "+checkers)
	if workspaces.reason != "" {
		lines = append(lines, "Workspaces  "+workspaces.reason)
	}
	for _, member := range workspaces.list {
		found := member.(*jsv.Object)
		lines = append(lines, "Workspace  "+found.Str("name")+" ("+textOr(found.Get("location"), "null")+")  "+
			textOr(found.Get("project"), "no config"))
	}
	lines = append(lines, diagnosticLine("Per-user server", server), diagnosticLine("Watch task", task),
		diagnosticLine("Refresh listener", listener))
	if editor.host != nil {
		lines = append(lines, diagnosticLine("Editor host", editor.host.report()),
			"VS Code API  "+firstNonEmpty(editor.host.api, "unknown")+"  required "+requiredAPI)
	}
	lines = append(lines, diagnosticLine("Editor", editorObject))
	for _, extra := range []string{selection, conflict} {
		if extra != "" {
			lines = append(lines, extra)
		}
	}
	for index, line := range lines {
		lines[index] = reportLineBreaks.Replace(line)
	}
	env.say("%s", system.TerminalSafe(strings.Join(lines, "\n")))
	return 0, nil
}
