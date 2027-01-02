package agentinit

// `agent init` integrations: registers the after-edit hook and the MCP server for each AI coding tool in the files that
// tool documents, from the project's installed loadwise package. Every tool runs the same hook script and the same MCP
// command; only the file location and its JSON or TOML shape differ.

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/tomledit"
)

const (
	serverName         = "loadwise"
	legacyPluginID     = "loadwise@loadwise"
	installedHook      = "agent/hooks/check-edited-file.mjs"
	hookScript         = "node_modules/loadwise/" + installedHook
	installedCliScript = "dist/bin/loadwise.js"
	// Earlier versions installed a Claude Code `/loadwise` command. Removal still recognises it by its marker line or
	// by the description line every shipped copy carried.
	legacyCommandFile        = ".claude/commands/loadwise.md"
	legacyCommandMarker      = "<!-- loadwise:agent-command -->"
	legacyCommandDescription = "description: Check a project or fix its Loadwise findings in this session"
	// A line in the hook scripts written for Cline that tells them apart from a script the user wrote.
	scriptMarker = "# loadwise:agent-hook"
	installHint  = "Install loadwise in this project (npm install --save-dev loadwise) and rerun npx loadwise agent init to set up the agent hooks and MCP servers."
	on           = "on"
	off          = "off"
)

// hookCommand runs the project's installed hook script, found by walking up from the project directory (or the session
// directory), so a subfolder session or a hoisted install still resolves it. It exits 0 silently when nothing is
// installed yet. No `$`, backticks or single quotes outside the script's own strings, so Git Bash, cmd and PowerShell
// pass it through.
func hookCommand(toolID string) string {
	projectDir := "process.cwd()"
	if toolID == "claude" {
		projectDir = "process.env.CLAUDE_PROJECT_DIR||process.cwd()"
	}
	return `node -e "` +
		"const p=require('path'),f=require('fs'),o=require('os');" +
		"let d=p.resolve(" + projectDir + ");" +
		"for(;;){const u=p.dirname(d);if(u===d||p.relative(d,o.tmpdir())===''||p.relative(d,o.homedir())==='')break;" +
		"const s=p.join(d,'" + hookScript + "');" +
		"if(f.existsSync(s)){process.argv=[process.argv[0],s,'" + toolID + "'];import(require('url').pathToFileURL(s).href);break}" +
		"if(f.existsSync(p.join(d,'.git')))break;d=u}" + `"`
}

type hookTarget struct {
	file, event, matcher string
	handler              *jsv.Object
	// flat: handlers sit directly under the event, with a `version` field (Copilot, Grok Build). root: the file is the
	// hooks object itself (Devin). Otherwise `hooks.<event>` holds `{ matcher, hooks }` groups.
	flat, root bool
}

// scriptHook is a hook script for a tool that runs executables by path. It runs the same launcher as the JSON hooks.
type scriptHook struct {
	file, toolMode string
	// The script prints this when the launcher stays silent, as the Cline extension expects a JSON result.
	fallbackOutput string
}

type mcpTarget struct {
	file   string
	toml   bool
	global bool
	// Only the documented fields: some tools have no `type` field for stdio servers.
	withType bool
	// Grok Build expands this variable in `command` and `args`, so the entry does not depend on where the tool starts.
	projectVariable string
	// Codex starts servers from the session folder, which can be below the project root, so its entry finds the install
	// by walking up from there.
	walkUp bool
}

type agentTool struct {
	name, id string
	// A tool other than Claude Code is configured when one of these paths exists or `--tools` names it.
	detect  []string
	hook    *hookTarget
	scripts []scriptHook
	mcp     *mcpTarget
}

func object(members ...jsv.Member) *jsv.Object { return jsv.NewObject(members...) }

func member(key string, value jsv.Value) jsv.Member { return jsv.Member{Key: key, Value: value} }

func commandHandler(tool string, extra ...jsv.Member) *jsv.Object {
	return object(append([]jsv.Member{member("type", "command"), member("command", hookCommand(tool))}, extra...)...)
}

// agentTools: the sources for each location and format are listed in docs/ai-agents.mdx. It is built for each run,
// since an edit puts a handler into the file's own objects.
func agentTools() []agentTool {
	return []agentTool{
		{name: "Claude Code", id: "claude",
			hook: &hookTarget{file: ".claude/settings.json", event: "PostToolUse", matcher: "Edit|Write|MultiEdit",
				handler: commandHandler("claude", member("timeout", 30.0))},
			// GitHub Copilot CLI and VS Code read this workspace-root file too.
			mcp: &mcpTarget{file: ".mcp.json", withType: true}},
		{name: "GitHub Copilot", id: "copilot",
			detect: []string{".github/copilot-instructions.md", ".github/hooks", ".github/copilot"},
			// The cloud agent runs only `bash`, and the same launcher string is valid in bash and PowerShell.
			hook: &hookTarget{file: ".github/hooks/loadwise.json", event: "postToolUse", matcher: "edit|create", flat: true,
				handler: object(member("type", "command"), member("matcher", "edit|create"), member("bash", hookCommand("copilot")),
					member("powershell", hookCommand("copilot")), member("timeoutSec", 30.0))}},
		{name: "Gemini CLI", id: "gemini", detect: []string{".gemini"},
			// Gemini runs hooks in the project directory; its timeout is in milliseconds.
			hook: &hookTarget{file: ".gemini/settings.json", event: "AfterTool", matcher: "write_file|replace",
				handler: object(member("name", serverName), member("type", "command"), member("command", hookCommand("gemini")),
					member("timeout", 30000.0))},
			mcp: &mcpTarget{file: ".gemini/settings.json"}},
		{name: "Codex", id: "codex", detect: []string{".codex"},
			// Codex runs hooks in the session directory and matches apply_patch edits as Edit or Write.
			hook: &hookTarget{file: ".codex/hooks.json", event: "PostToolUse", matcher: "Edit|Write",
				handler: commandHandler("codex", member("timeout", 30.0))},
			mcp: &mcpTarget{file: ".codex/config.toml", toml: true, walkUp: true}},
		{name: "Grok Build (formerly Cursor)", id: "cursor", detect: []string{".cursor"},
			// Only postToolUse can return `additional_context`; project hooks run from the project root.
			hook: &hookTarget{file: ".cursor/hooks.json", event: "postToolUse", matcher: "Write", flat: true,
				handler: object(member("command", hookCommand("cursor")), member("matcher", "Write"), member("timeout", 30.0))},
			mcp: &mcpTarget{file: ".cursor/mcp.json", withType: true, projectVariable: "${workspaceFolder}"}},
		{name: "Devin (formerly Windsurf)", id: "devin", detect: []string{".devin", ".windsurf"},
			// The whole file is a hooks object in Claude Code's format.
			hook: &hookTarget{file: ".devin/hooks.v1.json", event: "PostToolUse", matcher: "write|edit|apply_patch", root: true,
				handler: commandHandler("devin")},
			mcp: &mcpTarget{file: ".devin/mcp_config.json"}},
		{name: "Cline", id: "cline", detect: []string{".clinerules", ".cline"},
			// The CLI and SDK read `.cline/hooks`; the VS Code extension reads `.clinerules/hooks` and only on macOS and Linux.
			scripts: []scriptHook{
				{file: ".cline/hooks/PostToolUse.sh", toolMode: "cline-cli"},
				{file: ".clinerules/hooks/PostToolUse", toolMode: "cline", fallbackOutput: `{"cancel":false}`},
			},
			// Cline reads MCP servers only from this one user-level file, for every project.
			mcp: &mcpTarget{file: ".cline/data/settings/cline_mcp_settings.json", global: true}},
	}
}

// ValidateTools refuses a `--tools` id that names no tool to add.
func ValidateTools(tools []string) error {
	for _, id := range tools {
		if id == "claude" || !slices.ContainsFunc(agentTools(), func(tool agentTool) bool { return tool.id == id }) {
			return mistake("--tools accepts copilot, gemini, codex, cursor, devin and cline.")
		}
	}
	return nil
}

// Options is what one setup or removal does; an empty Hooks or MCP skips that part.
type Options struct {
	Hooks, MCP string
	// Tools to configure even without their project folder.
	Tools []string
	// Also write configuration that only exists outside the project.
	Global bool
	// NodePath is the Node the machine-specific MCP entry starts; PackageRoot is the folder of this installation.
	NodePath, PackageRoot string
	Warnings              io.Writer
}

type setup struct {
	Options
	root         string
	written      []string
	skippedHooks map[string]bool
}

func (run *setup) warn(message string) { io.WriteString(run.Warnings, message+"\n") }

// Integrations sets up or removes the integrations in root. It returns one line per file it wrote or removed, then
// which tools were covered.
func Integrations(root string, options Options) ([]string, error) {
	defer scanservice.EnableGit()()
	if err := ValidateTools(options.Tools); err != nil {
		return nil, err
	}
	// Each integration needs its own entry point. Removal works without either.
	missingHook := options.Hooks == on && findInstalledPackage(root, installedHook) == ""
	missingCLI := options.MCP == on && findInstalledPackage(root, installedCliScript) == ""
	if missingHook || missingCLI {
		io.WriteString(options.Warnings, installHint+"\n")
		if missingHook {
			options.Hooks = ""
		}
		if missingCLI {
			options.MCP = ""
		}
	}
	run := &setup{Options: options, root: root, written: []string{}, skippedHooks: map[string]bool{}}
	for _, tool := range agentTools() {
		if run.Hooks != "" && run.isSelected(tool, run.Hooks, false) {
			if err := run.setUpHook(tool); err != nil {
				return nil, err
			}
		}
		if run.MCP != "" && run.isSelected(tool, run.MCP, true) {
			if err := run.setUpMCP(tool, run.MCP); err != nil {
				return nil, err
			}
		}
	}
	if run.Hooks == on || run.MCP == on {
		run.written = append(run.written, run.coverage()...)
	}
	return run.written, nil
}

func (run *setup) isDetected(tool agentTool) bool {
	if tool.detect == nil || slices.Contains(run.Tools, tool.id) {
		return true
	}
	return slices.ContainsFunc(tool.detect, func(relative string) bool { return PathExists(filepath.Join(run.root, relative)) })
}

func (run *setup) isSelected(tool agentTool, action string, mcpPart bool) bool {
	// A file in the user's home folder is only written when `--global` asks for it. Removal always checks it, and
	// removes only an entry that points at this project.
	if mcpPart && tool.mcp != nil && tool.mcp.global {
		return action == off || run.Global
	}
	// Removal cleans every project file Loadwise may have written, whether or not the folder is still in use.
	return action == off || run.isDetected(tool)
}

func (run *setup) coverage() []string {
	covered, skipped := []string{}, []string{}
	for _, tool := range agentTools() {
		hookOn := (tool.hook != nil || tool.scripts != nil) && run.Hooks == on && run.isDetected(tool) && !run.skippedHooks[tool.id]
		mcpOn := tool.mcp != nil && run.MCP == on && run.isSelected(tool, on, true)
		if !run.isDetected(tool) && !mcpOn {
			skipped = append(skipped, tool.name+" (--tools "+tool.id+")")
			continue
		}
		parts := []string{}
		if hookOn {
			parts = append(parts, "hook")
		}
		if mcpOn {
			parts = append(parts, "MCP")
		}
		if len(parts) > 0 {
			covered = append(covered, tool.name+" ("+strings.Join(parts, ", ")+")")
		}
	}
	lines := []string{}
	if len(covered) > 0 {
		lines = append(lines, "Configured: "+strings.Join(covered, ", ")+".")
	}
	if len(skipped) > 0 {
		lines = append(lines, "Not detected, add with: "+strings.Join(skipped, ", ")+".")
	}
	return lines
}

// findInstalledPackage finds the nearest local or hoisted Loadwise package containing the requested file.
func findInstalledPackage(root, requiredFile string) string {
	directory, err := filepath.Abs(root)
	if err != nil {
		return ""
	}
	home, _ := os.UserHomeDir()
	for {
		if directory == filepath.Dir(directory) || samePath(directory, home) || samePath(directory, os.TempDir()) {
			return ""
		}
		installed := filepath.Join(directory, "node_modules/loadwise")
		if info, err := observed.Stat(filepath.Join(installed, requiredFile)); err == nil {
			if info.Mode().IsRegular() {
				return installed
			}
			// The generated launchers stop at the first existing path, even if they cannot import it.
			if requiredFile == installedHook || requiredFile == installedCliScript {
				return ""
			}
		}
		if PathExists(filepath.Join(directory, ".git")) {
			return ""
		}
		directory = filepath.Dir(directory)
	}
}

// InstalledSchema is the schema path relative to the starter config, or "" without a local schema.
func InstalledSchema(root string) string {
	const schemaFile = "schema/loadwise.config.schema.json"
	const localSchema = "./node_modules/loadwise/" + schemaFile
	// A search boundary can itself be the requested project, even though its install is never inherited.
	if info, err := observed.Stat(filepath.Join(root, localSchema)); err == nil && info.Mode().IsRegular() {
		return localSchema
	}
	installed := findInstalledPackage(root, schemaFile)
	if installed == "" {
		return ""
	}
	relative := system.RelativePosix(root, filepath.Join(installed, schemaFile))
	if strings.HasPrefix(relative, "../") {
		return relative
	}
	return "./" + relative
}

// ServerConfig is the machine-specific MCP entry: for files outside the project and for `--print-config`.
func ServerConfig(nodePath, packageRoot, directory string) *jsv.Object {
	return object(member("type", "stdio"), member("command", nodePath), member("args",
		[]any{filepath.Join(packageRoot, installedCliScript), "agent", "mcp", directory}))
}

// portableServerConfig: project files are committed and shared, so they name node and a path relative to the project
// folder. The server starts in that folder, and `agent mcp` without a directory uses it.
func portableServerConfig(root string, target *mcpTarget) *jsv.Object {
	installed := findInstalledPackage(root, installedCliScript)
	if installed == "" {
		installed = filepath.Join(root, "node_modules/loadwise")
	}
	script := system.RelativePosix(root, filepath.Join(installed, installedCliScript))
	if target.projectVariable != "" {
		script = target.projectVariable + "/" + script
	}
	args := []any{script, "agent", "mcp"}
	if target.projectVariable != "" {
		args = append(args, target.projectVariable)
	}
	return object(member("type", "stdio"), member("command", "node"), member("args", args))
}

// walkUpServerConfig walks up from the session folder to the installed CLI, like hookCommand, and runs `agent mcp`.
func walkUpServerConfig() *jsv.Object {
	script := "const p=require('path'),f=require('fs'),o=require('os');" +
		"let d=process.cwd();" +
		"for(;;){const u=p.dirname(d);if(u===d||p.relative(d,o.tmpdir())===''||p.relative(d,o.homedir())==='')break;" +
		"const s=p.join(d,'node_modules/loadwise/" + installedCliScript + "');" +
		"if(f.existsSync(s)){process.argv=[process.argv[0],s,'agent','mcp'];import(require('url').pathToFileURL(s).href);break}" +
		"if(f.existsSync(p.join(d,'.git')))break;d=u}"
	return object(member("type", "stdio"), member("command", "node"), member("args", []any{"-e", script}))
}

func (run *setup) serverEntry(target *mcpTarget) *jsv.Object {
	var entry *jsv.Object
	switch {
	case target.walkUp:
		entry = walkUpServerConfig()
	case target.global:
		entry = ServerConfig(run.NodePath, run.PackageRoot, run.root)
	default:
		entry = portableServerConfig(run.root, target)
	}
	if !target.withType {
		entry.Delete("type")
	}
	return entry
}

// clineSettingsOverride: a relative override would resolve against wherever agent init runs, so only an absolute path
// is used.
func (run *setup) clineSettingsOverride() string {
	override := os.Getenv("CLINE_MCP_SETTINGS_PATH")
	if override == "" || isAbsolute(override) {
		return override
	}
	run.warn("Ignored CLINE_MCP_SETTINGS_PATH=" + override + ": it is not an absolute path.")
	return ""
}

// resolveTarget is the file of a target; "" for one to skip, when a parent of it is a plain file (Cline allows a single
// `.clinerules` file).
func (run *setup) resolveTarget(file string, global bool, action string) (string, error) {
	// Cline documents CLINE_MCP_SETTINGS_PATH as an override for its settings file.
	if global {
		if override := run.clineSettingsOverride(); override != "" {
			return override, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, file), nil
	}
	filename := filepath.Join(run.root, file)
	root, err := fixwrite.RealTarget(run.root)
	if err != nil {
		return "", err
	}
	resolved, err := fixwrite.RealTarget(filename)
	if err != nil {
		if system.ErrorCode(err) != "ENOTDIR" {
			return "", err
		}
		if action == on {
			run.warn("Skipped " + file + ": a folder it needs exists as a file.")
		}
		return "", nil
	}
	if relative := relativePath(root, resolved); relative == "" || strings.HasPrefix(relative, "..") || isAbsolute(relative) {
		return "", refusal("Refusing to write " + file + " outside project root: " + filename)
	}
	return filename, nil
}

func writeOrRemove(filename, text string) error {
	if trimmed := jskit.Trim(text); trimmed == "" || trimmed == "{}" {
		return fixwrite.UnlinkWithRetry(filename, nil)
	}
	if err := makeDirectories(filepath.Dir(filename)); err != nil {
		return err
	}
	return fixwrite.WriteFileAtomic(filename, text, nil)
}

// updateJSONFile applies edit to the parsed file and writes it back only when the content changed. A file that is not a
// JSON object is reported and left alone. It returns true when the file was written or removed.
func (run *setup) updateJSONFile(filename, action string, edit func(*jsv.Object)) (bool, error) {
	text, exists, err := readUserText(filename)
	if errors.Is(err, errNotUTF8) {
		run.warn("Skipped " + filename + ": " + notUTF8Reason)
		return false, nil
	}
	if err != nil || (!exists && action == off) {
		return false, err
	}
	var value jsv.Value = object()
	if exists {
		if value, err = parseJSON(text); err != nil {
			run.warn("Skipped " + filename + ": it could not be parsed as JSON (comments are not supported); left unchanged.")
			return false, nil
		}
	}
	settings, ok := value.(*jsv.Object)
	if !ok {
		run.warn("Skipped " + filename + ": it is not a JSON object; left unchanged.")
		return false, nil
	}
	before := jsv.MustStringify(settings, 0)
	edit(settings)
	if jsv.MustStringify(settings, 0) == before {
		return false, nil
	}
	return true, writeOrRemove(filename, serializeJSON(settings, text, exists))
}

func isRecord(value jsv.Value) bool {
	_, ok := value.(*jsv.Object)
	return ok
}

func isArray(value jsv.Value) bool {
	_, ok := value.([]any)
	return ok
}

// hasMalformedValue: a value of the wrong type is the user's to fix; overwriting it would lose whatever it held.
func (run *setup) hasMalformedValue(parent *jsv.Object, key, file string, isValid func(jsv.Value) bool) bool {
	value := parent.Get(key)
	if jsv.IsUndefined(value) || isValid(value) {
		return false
	}
	run.warn("Skipped " + file + `: its "` + key + `" value has an unexpected type; left unchanged.`)
	return true
}

func childObject(parent *jsv.Object, key string) *jsv.Object {
	if existing := parent.Object(key); existing != nil {
		return existing
	}
	created := object()
	parent.Set(key, created)
	return created
}

func dropIfEmpty(parent *jsv.Object, key string) {
	value := parent.Get(key)
	record, isObject := value.(*jsv.Object)
	items, isList := value.([]any)
	if (isObject && record.Len() == 0) || (isList && len(items) == 0) {
		parent.Delete(key)
	}
}

func isOurHook(hook jsv.Value) bool {
	record, ok := hook.(*jsv.Object)
	if !ok {
		return false
	}
	return strings.Contains(record.Str("command"), hookScript) || strings.Contains(record.Str("bash"), hookScript)
}

func otherHooks(hooks []any) []any {
	return slices.DeleteFunc(slices.Clone(hooks), func(hook any) bool { return isOurHook(hook) })
}

func sameJSON(first, second jsv.Value) bool {
	return jsv.MustStringify(first, 0) == jsv.MustStringify(second, 0)
}

func withoutOurFlatHook(settings *jsv.Object, event string) {
	hooks := settings.Object("hooks")
	if hooks == nil {
		return
	}
	existing, ok := hooks.Array(event)
	if !ok {
		return
	}
	hooks.Set(event, otherHooks(existing))
	dropIfEmpty(hooks, event)
	dropIfEmpty(settings, "hooks")
	// `version` alone is not worth keeping in a file Loadwise created.
	if keys := settings.Keys(); len(keys) == 1 && keys[0] == "version" {
		settings.Delete("version")
	}
}

func withOurFlatHook(settings *jsv.Object, target *hookTarget) {
	if version := settings.Get("version"); version == nil || jsv.IsUndefined(version) {
		settings.Set("version", 1.0)
	}
	hooks := childObject(settings, "hooks")
	existing, _ := hooks.Array(target.event)
	ours := slices.DeleteFunc(slices.Clone(existing), func(hook any) bool { return !isOurHook(hook) })
	if len(ours) == 1 && sameJSON(ours[0], target.handler) {
		return
	}
	hooks.Set(target.event, append(otherHooks(existing), target.handler))
}

// ourGroupHooks is the handlers of a `{ matcher, hooks }` group that holds Loadwise's hook.
func ourGroupHooks(group jsv.Value) (*jsv.Object, []any, bool) {
	record, ok := group.(*jsv.Object)
	if !ok {
		return nil, nil, false
	}
	hooks, ok := record.Array("hooks")
	return record, hooks, ok && slices.ContainsFunc(hooks, func(hook any) bool { return isOurHook(hook) })
}

// groupsWithoutOurHook: ours is written in a group of its own; anything a user added beside it is kept.
func groupsWithoutOurHook(groups []any) []any {
	kept := []any{}
	for _, group := range groups {
		record, hooks, ours := ourGroupHooks(group)
		if !ours {
			kept = append(kept, group)
			continue
		}
		if remaining := otherHooks(hooks); len(remaining) > 0 {
			copied := record.Clone()
			copied.Set("hooks", remaining)
			kept = append(kept, copied)
		}
	}
	return kept
}

func withoutOurHook(settings *jsv.Object, event string) {
	hooks := settings.Object("hooks")
	if hooks == nil {
		return
	}
	existing, ok := hooks.Array(event)
	if !ok {
		return
	}
	hooks.Set(event, groupsWithoutOurHook(existing))
	dropIfEmpty(hooks, event)
	dropIfEmpty(settings, "hooks")
}

// withOurHook: every supported format nests handlers as `hooks.<event>[{ matcher, hooks: [handler] }]`.
func withOurHook(settings *jsv.Object, target *hookTarget) {
	ourGroup := object(member("matcher", target.matcher), member("hooks", []any{target.handler}))
	hooks := childObject(settings, "hooks")
	existing, _ := hooks.Array(target.event)
	ours := slices.DeleteFunc(slices.Clone(existing), func(group any) bool {
		_, _, mine := ourGroupHooks(group)
		return !mine
	})
	if len(ours) == 1 && sameJSON(ours[0], ourGroup) {
		return
	}
	// Edited in place: the root-shaped Devin file passes the event map itself as `hooks`, so it must stay attached.
	hooks.Set(target.event, append(groupsWithoutOurHook(existing), ourGroup))
}

// updateTOMLFile: Codex keeps MCP servers in TOML. Loadwise owns one `[mcp_servers.loadwise]` table and edits only that
// table's text, keeping the keys and comments a user added to it.
func (run *setup) updateTOMLFile(filename, action string, entry *jsv.Object) (bool, error) {
	original, _, err := readUserText(filename)
	if errors.Is(err, errNotUTF8) {
		run.warn("Skipped " + filename + ": " + notUTF8Reason)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Compared and edited with LF endings, then written back with the file's own ending.
	lineEnding := newlineOf(original)
	text := strings.ReplaceAll(original, "\r\n", "\n")
	lines := tomledit.Lines(text)
	table := tomledit.OwnTable(lines, serverName)
	if tomledit.HasUneditableServers(lines, table) {
		run.warn("Skipped " + filename + ": it defines mcp_servers in a form agent init does not edit.")
		return false, nil
	}
	block, current := "", ""
	if action == on {
		block = tomledit.Block(tomlEntries(entry), serverName, "")
	}
	if table != nil {
		current = text[table.Start:table.End]
		if action == on {
			block = tomledit.Updated(current, tomlEntries(entry))
		}
	}
	if jskit.TrimEnd(current) == jskit.TrimEnd(block) {
		return false, nil
	}
	// Kept even when Loadwise's table was its only content, like the JSON MCP files: the file is the user's.
	if err := makeDirectories(filepath.Dir(filename)); err != nil {
		return false, err
	}
	written := strings.ReplaceAll(tomledit.WithTable(text, table, block), "\n", lineEnding)
	return true, fixwrite.WriteFileAtomic(filename, written, nil)
}

func tomlEntries(entry *jsv.Object) []tomledit.Entry {
	entries := []tomledit.Entry{}
	for _, field := range entry.Members() {
		value := field.Value
		if items, ok := value.([]any); ok {
			texts := make([]string, len(items))
			for index, item := range items {
				texts[index], _ = item.(string)
			}
			value = texts
		}
		entries = append(entries, tomledit.Entry{Key: field.Key, Value: value})
	}
	return entries
}

// legacyPluginEnabled: the removed Claude Code plugin ran the same hook; adding the project hook too would check every
// edit twice.
func legacyPluginEnabled(root string) bool {
	home, _ := os.UserHomeDir()
	for _, filename := range []string{
		filepath.Join(root, ".claude/settings.json"),
		filepath.Join(root, ".claude/settings.local.json"),
		filepath.Join(home, ".claude/settings.json"),
	} {
		text, exists, err := readUserText(filename)
		if !exists || err != nil {
			continue
		}
		value, err := parseJSON(text)
		settings, ok := value.(*jsv.Object)
		if err != nil || !ok {
			continue
		}
		if enabled := settings.Object("enabledPlugins"); enabled != nil && enabled.Get(legacyPluginID) == true {
			return true
		}
	}
	return false
}

func (run *setup) removeLegacyClaudeCommand() error {
	filename, err := run.resolveTarget(legacyCommandFile, false, off)
	if err != nil || filename == "" {
		return err
	}
	existing, exists, err := readUserText(filename)
	notUTF8 := errors.Is(err, errNotUTF8)
	if (err != nil && !notUTF8) || !exists {
		return err
	}
	if notUTF8 || (!strings.Contains(existing, legacyCommandMarker) && !strings.Contains(existing, legacyCommandDescription)) {
		run.warn("Left " + filename + " in place: it is not a command that loadwise installed.")
		return nil
	}
	if err := fixwrite.UnlinkWithRetry(filename, nil); err != nil {
		return err
	}
	run.written = append(run.written, "Removed "+filename)
	return nil
}

func scriptContent(script scriptHook) string {
	launch := hookCommand(script.toolMode)
	lines := []string{
		"#!/bin/sh",
		scriptMarker + " (managed by npx loadwise agent init)",
		"# Runs from the project root; the launcher finds the installed hook script and stays silent without one.",
		`cd "$(dirname "$0")/../.." 2>/dev/null || exit 1`,
	}
	if script.fallbackOutput == "" {
		lines = append(lines, "exec "+launch)
	} else {
		// The format of the first printf holds a real line feed, as the TypeScript template writes it.
		lines = append(lines, "output=$("+launch+") || exit $?",
			`if [ -n "$output" ]; then printf '%s`+"\n"+`' "$output"; else printf '%s`+"\n"+`' '`+script.fallbackOutput+`'; fi`)
	}
	return strings.Join(lines, "\n") + "\n"
}

func (run *setup) setUpScriptHook(tool agentTool, script scriptHook) error {
	filename, err := run.resolveTarget(script.file, false, run.Hooks)
	if err != nil || filename == "" {
		return err
	}
	existing, exists, err := readUserText(filename)
	notUTF8 := errors.Is(err, errNotUTF8)
	if (err != nil && !notUTF8) || (!exists && run.Hooks == off) {
		return err
	}
	if exists && (notUTF8 || !strings.Contains(existing, scriptMarker)) {
		run.warn("Left " + filename + " in place: it is not a hook that loadwise installed.")
		return nil
	}
	if run.Hooks == off {
		if err := fixwrite.UnlinkWithRetry(filename, nil); err != nil {
			return err
		}
		run.written = append(run.written, "Removed the loadwise hook "+filename)
		return nil
	}
	content := scriptContent(script)
	if exists && existing == content {
		return nil
	}
	err = makeDirectories(filepath.Dir(filename))
	if err == nil {
		err = fixwrite.WriteFileAtomic(filename, content, nil)
	}
	if err != nil {
		// `.clinerules` can be Cline's single-file form, which has no `hooks` folder to hold a script.
		var blocked blockedByFile
		if errors.As(err, &blocked) || system.ErrorCode(err) == "ENOTDIR" || system.ErrorCode(err) == "EEXIST" {
			run.warn("Skipped " + script.file + ": a folder it needs exists as a file.")
			return nil
		}
		return err
	}
	if err := os.Chmod(filename, executableMode); err != nil {
		return err
	}
	run.written = append(run.written, "Wrote "+filename+": "+tool.name+" PostToolUse hook script")
	run.recordExecutableBit(script.file)
	return nil
}

// recordExecutableBit: chmod does nothing on Windows, and git would record the script as 100644. A tracked script gets
// its mode fixed in the index, and the output names that index change or its failure.
func (run *setup) recordExecutableBit(file string) {
	if runtime.GOOS != "windows" {
		return
	}
	tracked := system.RunGit(run.root, []string{"ls-files", "--error-unmatch", "--", file}).OK
	switch {
	case !tracked:
		run.written = append(run.written, "Run once the file is committed so it stays executable: git add --chmod=+x "+file)
	case system.RunGit(run.root, []string{"update-index", "--chmod=+x", "--", file}).OK:
		run.written = append(run.written, "Changed the Git index: marked "+file+" executable")
	default:
		run.written = append(run.written, "Could not mark "+file+" executable in the Git index. Run: git update-index --chmod=+x "+file)
	}
}

func (run *setup) setUpHook(tool agentTool) error {
	for _, script := range tool.scripts {
		if err := run.setUpScriptHook(tool, script); err != nil {
			return err
		}
	}
	if tool.id == "claude" && run.Hooks == off {
		if err := run.removeLegacyClaudeCommand(); err != nil {
			return err
		}
	}
	target := tool.hook
	if target == nil {
		return nil
	}
	if tool.id == "claude" && run.Hooks == on && legacyPluginEnabled(run.root) {
		run.warn("The " + legacyPluginID + " Claude Code plugin is still enabled and runs the same hook. Run /plugin uninstall loadwise in Claude Code, then rerun npx loadwise agent init.")
		run.skippedHooks[tool.id] = true
		return nil
	}
	hookFile, err := run.resolveTarget(target.file, false, run.Hooks)
	if err != nil || hookFile == "" {
		return err
	}
	changed, err := run.updateJSONFile(hookFile, run.Hooks, func(file *jsv.Object) { run.editHooks(file, target, hookFile) })
	if err != nil || !changed {
		return err
	}
	if run.Hooks != on {
		run.written = append(run.written, "Removed the loadwise hook from "+hookFile)
		return nil
	}
	command := target.handler.Str("command")
	if command == "" {
		command = target.handler.Str("bash")
	}
	run.written = append(run.written, "Wrote "+hookFile+": "+tool.name+" "+target.event+" hook (matcher "+target.matcher+") running "+command)
	return nil
}

func (run *setup) editHooks(file *jsv.Object, target *hookTarget, hookFile string) {
	adding := run.Hooks == on
	if adding && !target.root && run.hasMalformedValue(file, "hooks", hookFile, isRecord) {
		return
	}
	eventHooks := file
	if !target.root {
		eventHooks = file.Object("hooks")
	}
	if adding && eventHooks != nil && run.hasMalformedValue(eventHooks, target.event, hookFile, isArray) {
		return
	}
	settings := file
	if target.root {
		settings = object(member("hooks", file))
	}
	switch {
	case target.flat && adding:
		withOurFlatHook(settings, target)
	case target.flat:
		withoutOurFlatHook(settings, target.event)
	case adding:
		withOurHook(settings, target)
	default:
		withoutOurHook(settings, target.event)
	}
}

// pointsAtProject: Windows paths are case-insensitive, and a drive letter can be spelled either way.
func pointsAtProject(entry jsv.Value, root string) bool {
	record, ok := entry.(*jsv.Object)
	if !ok {
		return false
	}
	args, ok := record.Array("args")
	if !ok || len(args) == 0 {
		return false
	}
	directory, ok := args[len(args)-1].(string)
	if !ok {
		return false
	}
	comparable := func(value string) string {
		absolute, err := filepath.Abs(value)
		if err != nil {
			return value
		}
		if runtime.GOOS == "windows" {
			return jskit.ToLowerCase(absolute)
		}
		return absolute
	}
	return comparable(directory) == comparable(root)
}

func (run *setup) setUpMCP(tool agentTool, action string) error {
	target := tool.mcp
	if target == nil {
		return nil
	}
	filename, err := run.resolveTarget(target.file, target.global, action)
	if err != nil || filename == "" {
		return err
	}
	entry := run.serverEntry(target)
	var changed bool
	if target.toml {
		changed, err = run.updateTOMLFile(filename, action, entry)
	} else {
		changed, err = run.updateJSONFile(filename, action, func(value *jsv.Object) {
			run.editServers(value, target, filename, action, entry)
		})
	}
	if err != nil || !changed {
		return err
	}
	if action == on {
		run.written = append(run.written, "Wrote "+filename+": "+tool.name+" MCP server "+serverName+" = "+jsv.MustStringify(entry, 0))
	} else {
		run.written = append(run.written, "Removed MCP server "+serverName+" from "+filename)
	}
	return nil
}

// withUserKeys is entry with the keys a user added to the existing one, such as env.
func withUserKeys(existing jsv.Value, entry *jsv.Object) *jsv.Object {
	current, ok := existing.(*jsv.Object)
	if !ok {
		return entry
	}
	merged := current.Clone()
	for _, field := range entry.Members() {
		merged.Set(field.Key, field.Value)
	}
	return merged
}

func (run *setup) editServers(value *jsv.Object, target *mcpTarget, filename, action string, entry *jsv.Object) {
	if action == on && run.hasMalformedValue(value, "mcpServers", filename, isRecord) {
		return
	}
	var servers *jsv.Object
	if action == on {
		servers = childObject(value, "mcpServers")
	} else if servers = value.Object("mcpServers"); servers == nil {
		return
	}
	// A user-level file serves every project; leave the entry another project wrote.
	if target.global && servers.Has(serverName) && !pointsAtProject(servers.Get(serverName), run.root) {
		advice := ""
		if action == on {
			advice = " Remove that entry and rerun npx loadwise agent init to use this project."
		}
		run.warn("Left " + serverName + " in " + filename + ": it points at another project." + advice)
		return
	}
	if action == on {
		servers.Set(serverName, withUserKeys(servers.Get(serverName), entry))
		return
	}
	// The file and its now-empty `mcpServers` stay: the user may have created them.
	servers.Delete(serverName)
}
