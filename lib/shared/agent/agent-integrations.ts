// `agent init` integrations: registers the after-edit hook and the MCP server for each AI coding tool in the files
// that tool documents, from the project's installed loadwise package. Every tool runs the same hook script and the
// same MCP command; only the file location and its JSON or TOML shape differ.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { packagePath } from '../package-root.js';
import { realTarget } from '../system/real-target.js';
import { unlinkWithRetry, writeFileAtomic } from '../system/atomic-write.js';
import { hasUneditableServers, ownTomlTable, tomlBlock, tomlLines, withTomlTable } from './agent-toml.js';
import { isRecord } from '../system/is-record.js';
import { parseJsonFile } from '../system/read-json.js';
import { relativePosix } from '../system/posix-path.js';
import { runGit } from '../system/git.js';

type JsonObject = Record<string, unknown>;
type IntegrationAction = 'on' | 'off';

const serverName = 'loadwise';
const legacyPluginId = 'loadwise@loadwise';
const hookScript = 'node_modules/loadwise/agent/hooks/check-edited-file.mjs';
const installedCliScript = 'dist/bin/loadwise.js';
// Earlier versions installed a Claude Code `/loadwise` command. Removal still recognises it by its marker line or by
// the description line every shipped copy carried.
const legacyCommandFile = '.claude/commands/loadwise.md';
const legacyCommandMarker = '<!-- loadwise:agent-command -->';
const legacyCommandDescription = 'description: Check a project or fix its Loadwise findings in this session';
// A line in the hook scripts written for Cline that tells them apart from a script the user wrote.
const scriptMarker = '# loadwise:agent-hook';
const installHint =
  'Install loadwise in this project (npm install --save-dev loadwise) and rerun npx loadwise agent init to set up the agent hooks and MCP servers.';

// Runs the project's installed hook script, found by walking up from the project directory (or the session directory),
// so a subfolder session or a hoisted install still resolves it. It exits 0 silently when nothing is installed yet.
// No `$`, backticks or single quotes outside the script's own strings, so Git Bash, cmd and PowerShell pass it through.
function hookCommand(toolId: string): string {
  const script = [
    "const p=require('path'),f=require('fs'),o=require('os');",
    'let d=p.resolve(process.env.CLAUDE_PROJECT_DIR||process.cwd());',
    "for(;;){const u=p.dirname(d);if(u===d||p.relative(d,o.tmpdir())===''||p.relative(d,o.homedir())==='')break;",
    `const s=p.join(d,'${hookScript}');`,
    `if(f.existsSync(s)){process.argv=[process.argv[0],s,'${toolId}'];import(require('url').pathToFileURL(s).href);break}`,
    "if(f.existsSync(p.join(d,'.git')))break;d=u}",
  ].join('');
  return `node -e "${script}"`;
}

interface HookTarget {
  file: string;
  event: string;
  matcher: string;
  handler: JsonObject;
  // `flat`: handlers sit directly under the event, with a `version` field (Copilot, Grok Build). `root`: the file is the
  // hooks object itself (Devin). Otherwise `hooks.<event>` holds `{ matcher, hooks }` groups.
  shape?: 'flat' | 'root';
}

// A hook script for a tool that runs executables by path. It runs the same launcher as the JSON hooks.
interface ScriptHook {
  file: string;
  toolMode: string;
  // The script prints this when the launcher stays silent, as the Cline extension expects a JSON result.
  fallbackOutput?: string;
}

interface McpTarget {
  file: string;
  format: 'json' | 'toml';
  // Only the documented fields: some tools have no `type` field for stdio servers.
  withType: boolean;
  global?: boolean;
  // Grok Build expands this variable in `command` and `args`, so the entry does not depend on where the tool starts.
  projectVariable?: string;
  // Codex starts servers from the session folder, which can be below the project root, so its entry finds the install
  // by walking up from there. The server then resolves the project root from that folder.
  walkUp?: boolean;
}

interface AgentTool {
  name: string;
  id: string;
  // A tool other than Claude Code is configured when one of these paths exists or `--tools` names it.
  detect?: string[];
  hook?: HookTarget;
  scripts?: ScriptHook[];
  mcp?: McpTarget;
}

// The sources for each location and format are listed in docs/ai-agents.mdx.
const agentTools: AgentTool[] = [
  {
    name: 'Claude Code',
    id: 'claude',
    hook: {
      file: '.claude/settings.json',
      event: 'PostToolUse',
      matcher: 'Edit|Write|MultiEdit',
      handler: { type: 'command', command: hookCommand('claude'), timeout: 30 },
    },
    // GitHub Copilot CLI and VS Code read this workspace-root file too, resolving relative paths from the folder that
    // holds it. The cloud agent takes MCP servers from repository settings instead. `.vscode/mcp.json` is VS Code's deprecated format, so it is not written.
    mcp: { file: '.mcp.json', format: 'json', withType: true },
  },
  {
    name: 'GitHub Copilot',
    id: 'copilot',
    detect: ['.github/copilot-instructions.md', '.github/hooks', '.github/copilot'],
    // Copilot CLI, the VS Code agent and the cloud agent read every `.github/hooks/*.json`. The cloud agent runs only
    // `bash`, and the same launcher string is valid in bash and PowerShell. Its MCP server is the shared `.mcp.json`
    // for the CLI and VS Code.
    hook: {
      file: '.github/hooks/loadwise.json',
      event: 'postToolUse',
      matcher: 'edit|create',
      shape: 'flat',
      handler: {
        type: 'command',
        matcher: 'edit|create',
        bash: hookCommand('copilot'),
        powershell: hookCommand('copilot'),
        timeoutSec: 30,
      },
    },
  },
  {
    name: 'Gemini CLI',
    id: 'gemini',
    detect: ['.gemini'],
    // Gemini runs hooks in the project directory; its timeout is in milliseconds.
    hook: {
      file: '.gemini/settings.json',
      event: 'AfterTool',
      matcher: 'write_file|replace',
      handler: { name: serverName, type: 'command', command: hookCommand('gemini'), timeout: 30_000 },
    },
    mcp: { file: '.gemini/settings.json', format: 'json', withType: false },
  },
  {
    name: 'Codex',
    id: 'codex',
    detect: ['.codex'],
    // Codex runs hooks in the session directory and matches apply_patch edits as Edit or Write.
    hook: {
      file: '.codex/hooks.json',
      event: 'PostToolUse',
      matcher: 'Edit|Write',
      handler: { type: 'command', command: hookCommand('codex'), timeout: 30 },
    },
    mcp: { file: '.codex/config.toml', format: 'toml', withType: false, walkUp: true },
  },
  {
    name: 'Grok Build (formerly Cursor)',
    id: 'cursor',
    detect: ['.cursor'],
    // Only postToolUse can return `additional_context`; project hooks run from the project root.
    hook: {
      file: '.cursor/hooks.json',
      event: 'postToolUse',
      matcher: 'Write',
      shape: 'flat',
      handler: { command: hookCommand('cursor'), matcher: 'Write', timeout: 30 },
    },
    mcp: { file: '.cursor/mcp.json', format: 'json', withType: true, projectVariable: '${workspaceFolder}' },
  },
  {
    name: 'Devin (formerly Windsurf)',
    id: 'devin',
    detect: ['.devin', '.windsurf'],
    // The whole file is a hooks object in Claude Code's format.
    hook: {
      file: '.devin/hooks.v1.json',
      event: 'PostToolUse',
      matcher: 'write|edit|apply_patch',
      shape: 'root',
      handler: { type: 'command', command: hookCommand('devin') },
    },
    mcp: { file: '.devin/mcp_config.json', format: 'json', withType: false },
  },
  {
    name: 'Cline',
    id: 'cline',
    detect: ['.clinerules', '.cline'],
    // The CLI and SDK read `.cline/hooks`; the VS Code extension reads `.clinerules/hooks` and only on macOS and Linux.
    scripts: [
      { file: '.cline/hooks/PostToolUse.sh', toolMode: 'cline-cli' },
      { file: '.clinerules/hooks/PostToolUse', toolMode: 'cline', fallbackOutput: '{"cancel":false}' },
    ],
    // Cline reads MCP servers only from this one user-level file, for every project.
    mcp: { file: '.cline/data/settings/cline_mcp_settings.json', format: 'json', withType: false, global: true },
  },
];

const toolIds = agentTools.map((tool) => tool.id);

// Machine-specific: for `--print-config` and for files outside the project.
function mcpServerConfig(directory: string): JsonObject {
  return {
    type: 'stdio',
    command: process.execPath,
    args: [packagePath(installedCliScript), 'agent', 'mcp', directory],
  };
}

// Project files are committed and shared, so they name node and a path relative to the project folder. The server
// starts in the project folder, and `agent mcp` without a directory uses it.
function portableServerConfig(root: string, target: McpTarget): JsonObject {
  const installed = findInstalledPackage(root) ?? path.join(root, 'node_modules/loadwise');
  const relative = relativePosix(root, path.join(installed, installedCliScript));
  const script = target.projectVariable ? `${target.projectVariable}/${relative}` : relative;
  const args = [script, 'agent', 'mcp'];
  return { type: 'stdio', command: 'node', args: target.projectVariable ? [...args, target.projectVariable] : args };
}

// Walks up from the session folder to the installed CLI, like `hookCommand`, and runs `agent mcp` from it.
function walkUpServerConfig(): JsonObject {
  const script = [
    "const p=require('path'),f=require('fs'),o=require('os');",
    'let d=process.cwd();',
    "for(;;){const u=p.dirname(d);if(u===d||p.relative(d,o.tmpdir())===''||p.relative(d,o.homedir())==='')break;",
    `const s=p.join(d,'node_modules/loadwise/${installedCliScript}');`,
    "if(f.existsSync(s)){process.argv=[process.argv[0],s,'agent','mcp'];import(require('url').pathToFileURL(s).href);break}",
    "if(f.existsSync(p.join(d,'.git')))break;d=u}",
  ].join('');
  return { type: 'stdio', command: 'node', args: ['-e', script] };
}

function serverEntry(root: string, target: McpTarget): JsonObject {
  if (target.walkUp) {
    const { type, ...launch } = walkUpServerConfig();
    return target.withType ? { type, ...launch } : launch;
  }
  const { type, ...launch } = target.global ? mcpServerConfig(root) : portableServerConfig(root, target);
  return target.withType ? { type, ...launch } : launch;
}

// The nearest node_modules/loadwise at or above the project, as for a hoisted workspace install.
function findInstalledPackage(root: string): string | undefined {
  let directory = path.resolve(root);
  for (;;) {
    if (
      directory === path.dirname(directory) ||
      !path.relative(directory, os.homedir()) ||
      !path.relative(directory, os.tmpdir())
    )
      return undefined;
    const installed = path.join(directory, 'node_modules/loadwise');
    if (fs.existsSync(path.join(installed, 'agent/hooks/check-edited-file.mjs'))) return installed;
    const parent = path.dirname(directory);
    if (fs.existsSync(path.join(directory, '.git'))) return undefined;
    directory = parent;
  }
}

// A relative override would resolve against wherever agent init runs, so only an absolute path is used.
function clineSettingsOverride(): string | undefined {
  const override = process.env.CLINE_MCP_SETTINGS_PATH;
  if (!override) return undefined;
  if (path.isAbsolute(override)) return override;
  console.warn(`Ignored CLINE_MCP_SETTINGS_PATH=${override}: it is not an absolute path.`);
  return undefined;
}

function targetFile(root: string, target: { file: string; global?: boolean }): string {
  // Cline documents CLINE_MCP_SETTINGS_PATH as an override for its settings file.
  if (target.global) return clineSettingsOverride() || path.join(os.homedir(), target.file);
  const filename = path.join(root, target.file);
  const rel = path.relative(realTarget(root), realTarget(filename));
  if (!rel || rel.startsWith('..') || path.isAbsolute(rel))
    throw new Error(`Refusing to write ${target.file} outside project root: ${filename}`);
  return filename;
}

// A parent of the file can be a plain file (Cline allows a single `.clinerules` file); skip such a target.
function resolveTarget(
  root: string,
  target: { file: string; global?: boolean },
  action: IntegrationAction,
): string | undefined {
  try {
    return targetFile(root, target);
  } catch (error) {
    if (!(error instanceof Error && 'code' in error && error.code === 'ENOTDIR')) throw error;
    if (action === 'on') console.warn(`Skipped ${target.file}: a folder it needs exists as a file.`);
    return undefined;
  }
}

function parseJson(text: string): unknown {
  return JSON.parse(text.replace(/^\uFEFF/, ''));
}

function readJsonObject(filename: string): JsonObject | undefined {
  try {
    const value: unknown = parseJsonFile(filename);
    return isRecord(value) ? value : undefined;
  } catch {
    return undefined;
  }
}

function readText(filename: string): string | undefined {
  return fs.existsSync(filename) ? fs.readFileSync(filename, 'utf8') : undefined;
}

function writeOrRemove(filename: string, text: string): void {
  if (text.trim() === '' || text.trim() === '{}') {
    unlinkWithRetry(filename);
    return;
  }
  fs.mkdirSync(path.dirname(filename), { recursive: true });
  writeFileAtomic(filename, text);
}

function detectIndent(text: string): string {
  return /^([ \t]+)"/m.exec(text)?.[1] ?? '  ';
}

// Keeps an existing file's indentation and line endings.
function serializeJson(value: JsonObject, original: string | undefined): string {
  if (original === undefined) return JSON.stringify(value, null, 2) + '\n';
  const serialized = JSON.stringify(value, null, detectIndent(original)) + '\n';
  return original.includes('\r\n') ? serialized.replaceAll('\n', '\r\n') : serialized;
}

// Applies `edit` to the parsed file and writes it back only when the content changed. A file that is not a JSON
// object is reported and left alone. Returns the file name when it was written or removed.
function updateJsonFile(
  filename: string,
  action: IntegrationAction,
  edit: (value: JsonObject) => void,
): string | undefined {
  const text = readText(filename);
  if (text === undefined && action === 'off') return undefined;
  let value: unknown;
  try {
    value = text === undefined ? {} : parseJson(text);
  } catch {
    console.warn(`Skipped ${filename}: it could not be parsed as JSON (comments are not supported); left unchanged.`);
    return undefined;
  }
  if (!isRecord(value)) {
    console.warn(`Skipped ${filename}: it is not a JSON object; left unchanged.`);
    return undefined;
  }
  const before = JSON.stringify(value);
  edit(value);
  if (JSON.stringify(value) === before) return undefined;
  writeOrRemove(filename, serializeJson(value, text));
  return filename;
}

// A value of the wrong type is the user's to fix; overwriting it would lose whatever it held.
function hasMalformedValue(parent: JsonObject, key: string, file: string, isValid: (value: unknown) => boolean) {
  const value = parent[key];
  if (value === undefined || isValid(value)) return false;
  console.warn(`Skipped ${file}: its "${key}" value has an unexpected type; left unchanged.`);
  return true;
}

function childObject(parent: JsonObject, key: string): JsonObject {
  const existing = parent[key];
  if (isRecord(existing)) return existing;
  const created: JsonObject = {};
  parent[key] = created;
  return created;
}

function dropIfEmpty(parent: JsonObject, key: string): void {
  const value = parent[key];
  if ((isRecord(value) && Object.keys(value).length === 0) || (Array.isArray(value) && value.length === 0))
    delete parent[key];
}

function isOurHook(hook: unknown): boolean {
  return (
    isRecord(hook) &&
    [hook.command, hook.bash].some((command) => typeof command === 'string' && command.includes(hookScript))
  );
}

function withoutOurFlatHook(settings: JsonObject, event: string): void {
  const hooks = settings.hooks;
  if (!isRecord(hooks) || !Array.isArray(hooks[event])) return;
  hooks[event] = hooks[event].filter((hook: unknown) => !isOurHook(hook));
  dropIfEmpty(hooks, event);
  dropIfEmpty(settings, 'hooks');
  // `version` alone is not worth keeping in a file Loadwise created.
  if (Object.keys(settings).join() === 'version') delete settings.version;
}

function withOurFlatHook(settings: JsonObject, target: HookTarget): void {
  settings.version ??= 1;
  const hooks = childObject(settings, 'hooks');
  const groups = hooks[target.event];
  const existing: unknown[] = Array.isArray(groups) ? groups : [];
  const ours = existing.filter(isOurHook);
  if (ours.length === 1 && JSON.stringify(ours[0]) === JSON.stringify(target.handler)) return;
  hooks[target.event] = [...existing.filter((hook: unknown) => !isOurHook(hook)), target.handler];
}

// Ours is written in a group of its own; keep anything a user added beside it.
function groupsWithoutOurHook(groups: unknown[]): unknown[] {
  return groups.flatMap((group: unknown) => {
    if (!isRecord(group) || !Array.isArray(group.hooks) || !group.hooks.some(isOurHook)) return [group];
    const remaining = group.hooks.filter((hook: unknown) => !isOurHook(hook));
    return remaining.length ? [{ ...group, hooks: remaining }] : [];
  });
}

function withoutOurHook(settings: JsonObject, event: string): void {
  const hooks = settings.hooks;
  if (!isRecord(hooks) || !Array.isArray(hooks[event])) return;
  hooks[event] = groupsWithoutOurHook(hooks[event]);
  dropIfEmpty(hooks, event);
  dropIfEmpty(settings, 'hooks');
}

// Every supported format nests handlers as `hooks.<event>[{ matcher, hooks: [handler] }]`.
function withOurHook(settings: JsonObject, target: HookTarget): void {
  const ourGroup = { matcher: target.matcher, hooks: [target.handler] };
  const hooks = childObject(settings, 'hooks');
  const current = hooks[target.event];
  const existingGroups: unknown[] = Array.isArray(current) ? current : [];
  const ourGroups = existingGroups.filter(
    (group: unknown) => isRecord(group) && Array.isArray(group.hooks) && group.hooks.some(isOurHook),
  );
  if (ourGroups.length === 1 && JSON.stringify(ourGroups[0]) === JSON.stringify(ourGroup)) return;
  // Edited in place: the root-shaped Devin file passes the event map itself as `hooks`, so it must stay attached.
  hooks[target.event] = [...groupsWithoutOurHook(existingGroups), ourGroup];
}

// Codex keeps MCP servers in TOML. Loadwise owns one `[mcp_servers.loadwise]` table and edits only that table's text.
function updateTomlFile(filename: string, action: IntegrationAction, entry: JsonObject): string | undefined {
  const original = readText(filename) ?? '';
  // Compared and edited with LF endings, then written back with the file's own ending.
  const lineEnding = original.includes('\r\n') ? '\r\n' : '\n';
  const text = original.replaceAll('\r\n', '\n');
  const lines = tomlLines(text);
  const table = ownTomlTable(lines, serverName);
  if (hasUneditableServers(lines, table)) {
    console.warn(`Skipped ${filename}: it defines mcp_servers in a form agent init does not edit.`);
    return undefined;
  }
  const block = action === 'on' ? tomlBlock(entry, serverName, table?.header) : '';
  const current = table ? text.slice(table.start, table.end) : '';
  if (current.trimEnd() === block.trimEnd()) return undefined;
  // Kept even when Loadwise's table was its only content, like the JSON MCP files: the file is the user's.
  fs.mkdirSync(path.dirname(filename), { recursive: true });
  writeFileAtomic(filename, withTomlTable(text, table, block).replaceAll('\n', lineEnding));
  return filename;
}

// The removed Claude Code plugin ran the same hook; adding the project hook too would check every edit twice.
function legacyPluginEnabled(root: string): boolean {
  const settingsFiles = [
    path.join(root, '.claude/settings.json'),
    path.join(root, '.claude/settings.local.json'),
    path.join(os.homedir(), '.claude/settings.json'),
  ];
  return settingsFiles.some((filename) => {
    const enabled = readJsonObject(filename)?.enabledPlugins;
    return isRecord(enabled) && enabled[legacyPluginId] === true;
  });
}

function removeLegacyClaudeCommand(root: string, written: string[]): void {
  const filename = resolveTarget(root, { file: legacyCommandFile }, 'off');
  if (!filename) return;
  const existing = readText(filename);
  if (existing === undefined) return;
  if (!existing.includes(legacyCommandMarker) && !existing.includes(legacyCommandDescription)) {
    console.warn(`Left ${filename} in place: it is not a command that loadwise installed.`);
    return;
  }
  unlinkWithRetry(filename);
  written.push(`Removed ${filename}`);
}

function scriptContent(script: ScriptHook): string {
  const launch = hookCommand(script.toolMode);
  const lines = [
    '#!/bin/sh',
    `${scriptMarker} (managed by npx loadwise agent init)`,
    '# Runs from the project root; the launcher finds the installed hook script and stays silent without one.',
    'cd "$(dirname "$0")/../.." 2>/dev/null || exit 1',
  ];
  if (script.fallbackOutput === undefined) return [...lines, `exec ${launch}`, ''].join('\n');
  return [
    ...lines,
    `output=$(${launch}) || exit $?`,
    `if [ -n "$output" ]; then printf '%s\n' "$output"; else printf '%s\n' '${script.fallbackOutput}'; fi`,
    '',
  ].join('\n');
}

function setUpScriptHook(
  root: string,
  tool: AgentTool,
  script: ScriptHook,
  action: IntegrationAction,
  written: string[],
): void {
  const filename = resolveTarget(root, script, action);
  if (!filename) return;
  const existing = readText(filename);
  if (existing === undefined && action === 'off') return;
  if (existing !== undefined && !existing.includes(scriptMarker)) {
    console.warn(`Left ${filename} in place: it is not a hook that loadwise installed.`);
    return;
  }
  if (action === 'off') {
    unlinkWithRetry(filename);
    written.push(`Removed the loadwise hook ${filename}`);
    return;
  }
  const content = scriptContent(script);
  if (existing === content) return;
  try {
    fs.mkdirSync(path.dirname(filename), { recursive: true });
    writeFileAtomic(filename, content);
  } catch (error) {
    // `.clinerules` can be Cline's single-file form, which has no `hooks` folder to hold a script.
    if (!(error instanceof Error && 'code' in error && (error.code === 'ENOTDIR' || error.code === 'EEXIST')))
      throw error;
    console.warn(`Skipped ${script.file}: a folder it needs exists as a file.`);
    return;
  }
  fs.chmodSync(filename, 0o755);
  written.push(`Wrote ${filename}: ${tool.name} PostToolUse hook script`);
  recordExecutableBit(root, script.file, written);
}

// chmod does nothing on Windows, and git would record the script as 100644. A tracked script gets its mode fixed in the
// index, and the output names that index change or its failure; a new one gets the command to run once it is added.
function recordExecutableBit(root: string, file: string, written: string[]): void {
  if (process.platform !== 'win32') return;
  const tracked = runGit(root, ['ls-files', '--error-unmatch', '--', file]).ok;
  const markExecutable = ['update-index', '--chmod=+x', '--', file];
  if (!tracked) written.push(`Run once the file is committed so it stays executable: git add --chmod=+x ${file}`);
  else if (runGit(root, markExecutable).ok) written.push(`Changed the Git index: marked ${file} executable`);
  else written.push(`Could not mark ${file} executable in the Git index. Run: git update-index --chmod=+x ${file}`);
}

function setUpHook(
  root: string,
  tool: AgentTool,
  action: IntegrationAction,
  written: string[],
  skippedHooks: Set<string>,
): void {
  for (const script of tool.scripts ?? []) setUpScriptHook(root, tool, script, action, written);
  if (tool.id === 'claude' && action === 'off') removeLegacyClaudeCommand(root, written);
  const target = tool.hook;
  if (!target) return;
  if (tool.id === 'claude' && action === 'on' && legacyPluginEnabled(root)) {
    console.warn(
      `The ${legacyPluginId} Claude Code plugin is still enabled and runs the same hook. Run /plugin uninstall loadwise in Claude Code, then rerun npx loadwise agent init.`,
    );
    skippedHooks.add(tool.id);
    return;
  }
  const hookFile = resolveTarget(root, target, action);
  if (!hookFile) return;
  const filename = updateJsonFile(hookFile, action, (file) => {
    if (action === 'on' && target.shape !== 'root' && hasMalformedValue(file, 'hooks', hookFile, isRecord)) return;
    const eventHooks = target.shape === 'root' ? file : file.hooks;
    if (action === 'on' && isRecord(eventHooks) && hasMalformedValue(eventHooks, target.event, hookFile, Array.isArray))
      return;
    const settings = target.shape === 'root' ? { hooks: file } : file;
    if (target.shape === 'flat') {
      if (action === 'on') withOurFlatHook(settings, target);
      else withoutOurFlatHook(settings, target.event);
    } else if (action === 'on') withOurHook(settings, target);
    else withoutOurHook(settings, target.event);
  });
  if (filename)
    written.push(
      action === 'on'
        ? `Wrote ${filename}: ${tool.name} ${target.event} hook (matcher ${target.matcher}) running ${String(target.handler.command ?? target.handler.bash)}`
        : `Removed the loadwise hook from ${filename}`,
    );
}

function pointsAtProject(entry: unknown, root: string): boolean {
  if (!isRecord(entry) || !Array.isArray(entry.args)) return false;
  const directory: unknown = entry.args.at(-1);
  if (typeof directory !== 'string') return false;
  // Windows paths are case-insensitive, and a drive letter can be spelled either way.
  const comparable = (value: string) =>
    process.platform === 'win32' ? path.resolve(value).toLowerCase() : path.resolve(value);
  return comparable(directory) === comparable(root);
}

function setUpMcp(root: string, tool: AgentTool, action: IntegrationAction, written: string[]): void {
  const target = tool.mcp;
  if (!target) return;
  const filename = resolveTarget(root, target, action);
  if (!filename) return;
  const entry = serverEntry(root, target);
  const changed =
    target.format === 'toml'
      ? updateTomlFile(filename, action, entry)
      : updateJsonFile(filename, action, (value) => {
          if (action === 'on' && hasMalformedValue(value, 'mcpServers', filename, isRecord)) return;
          const servers = action === 'on' ? childObject(value, 'mcpServers') : value.mcpServers;
          if (!isRecord(servers)) return;
          // A user-level file serves every project; leave the entry another project wrote.
          if (target.global && servers[serverName] !== undefined && !pointsAtProject(servers[serverName], root)) {
            console.warn(
              action === 'on'
                ? `Left ${serverName} in ${filename}: it points at another project. Remove that entry and rerun npx loadwise agent init to use this project.`
                : `Left ${serverName} in ${filename}: it points at another project.`,
            );
            return;
          }
          if (action === 'on') {
            servers[serverName] = entry;
            return;
          }
          // The file and its now-empty `mcpServers` stay: the user may have created them.
          delete servers[serverName];
        });
  if (!changed) return;
  written.push(
    action === 'on'
      ? `Wrote ${changed}: ${tool.name} MCP server ${serverName} = ${JSON.stringify(entry)}`
      : `Removed MCP server ${serverName} from ${changed}`,
  );
}

interface IntegrationOptions {
  hooks?: IntegrationAction;
  mcp?: IntegrationAction;
  // Tools to configure even without their project folder.
  tools?: string[];
  // Also write configuration that only exists outside the project.
  global?: boolean;
}

function isDetected(root: string, tool: AgentTool, options: IntegrationOptions): boolean {
  if (!tool.detect || options.tools?.includes(tool.id)) return true;
  return tool.detect.some((relative) => fs.existsSync(path.join(root, relative)));
}

function isSelected(
  root: string,
  tool: AgentTool,
  options: IntegrationOptions,
  action: IntegrationAction,
  part: 'hook' | 'mcp',
): boolean {
  // A file in the user's home folder is only written when `--global` asks for it. Removal always checks it, and
  // `setUpMcp` removes only an entry that points at this project.
  if (part === 'mcp' && tool.mcp?.global) return action === 'off' || options.global === true;
  // Removal cleans every project file Loadwise may have written, whether or not the folder is still in use.
  return action === 'off' || isDetected(root, tool, options);
}

function coverageSummary(root: string, options: IntegrationOptions, skippedHooks: Set<string>): string[] {
  const covered: string[] = [];
  const skipped: string[] = [];
  for (const tool of agentTools) {
    const hookOn =
      Boolean(tool.hook ?? tool.scripts) &&
      options.hooks === 'on' &&
      isDetected(root, tool, options) &&
      !skippedHooks.has(tool.id);
    const mcpOn = Boolean(tool.mcp) && options.mcp === 'on' && isSelected(root, tool, options, 'on', 'mcp');
    if (!isDetected(root, tool, options) && !mcpOn) {
      skipped.push(`${tool.name} (--tools ${tool.id})`);
      continue;
    }
    const parts = [hookOn && 'hook', mcpOn && 'MCP'];
    const enabled = parts.filter((part): part is string => typeof part === 'string');
    if (enabled.length) covered.push(`${tool.name} (${enabled.join(', ')})`);
  }
  const lines: string[] = [];
  if (covered.length) lines.push('Configured: ' + covered.join(', ') + '.');
  if (skipped.length) lines.push('Not detected, add with: ' + skipped.join(', ') + '.');
  return lines;
}

function validateTools(tools: string[] | undefined): void {
  const unknown = tools?.filter((id) => !toolIds.includes(id) || id === 'claude');
  if (unknown?.length) throw new Error('--tools accepts copilot, gemini, codex, cursor, devin and cline.');
}

// Returns one line per file it wrote or removed, then which tools were covered. A missing action skips that part.
function setUpIntegrations(root: string, options: IntegrationOptions): string[] {
  validateTools(options.tools);
  // Only setting up needs the install; removal works without it.
  if ((options.hooks === 'on' || options.mcp === 'on') && !findInstalledPackage(root)) {
    console.warn(installHint);
    return setUpIntegrations(root, {
      ...options,
      hooks: options.hooks === 'on' ? undefined : options.hooks,
      mcp: options.mcp === 'on' ? undefined : options.mcp,
    });
  }
  const written: string[] = [];
  const skippedHooks = new Set<string>();
  for (const tool of agentTools) {
    if (options.hooks && isSelected(root, tool, options, options.hooks, 'hook'))
      setUpHook(root, tool, options.hooks, written, skippedHooks);
    if (options.mcp && isSelected(root, tool, options, options.mcp, 'mcp')) setUpMcp(root, tool, options.mcp, written);
  }
  if (options.hooks === 'on' || options.mcp === 'on') written.push(...coverageSummary(root, options, skippedHooks));
  return written;
}

export { mcpServerConfig, setUpIntegrations, validateTools };
export type { IntegrationAction };
