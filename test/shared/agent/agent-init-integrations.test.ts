import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import type { TestContext } from 'node:test';
import { isolateHistory } from '../history-test-state.js';
import { tempDirectory } from '../temp-project.js';

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const hookScript = 'node_modules/loadwise/agent/hooks/check-edited-file.mjs';
const portableCli = 'node_modules/loadwise/dist/bin/loadwise.js';
const portableServer = { command: 'node', args: [portableCli, 'agent', 'mcp'] };
const cursorServer = {
  command: 'node',
  args: [`\${workspaceFolder}/${portableCli}`, 'agent', 'mcp', '${workspaceFolder}'],
};
// The launcher string every JSON hook runs, written out so a change to it has to change this test too.
function expectedLauncher(tool: string): string {
  return (
    `node -e "const p=require('path'),f=require('fs'),o=require('os');let d=p.resolve(process.env.CLAUDE_PROJECT_DIR||process.cwd());` +
    `for(;;){const u=p.dirname(d);if(u===d||p.relative(d,o.tmpdir())===''||p.relative(d,o.homedir())==='')break;const s=p.join(d,'${hookScript}');if(f.existsSync(s)){process.argv=[process.argv[0],s,'${tool}'];` +
    `import(require('url').pathToFileURL(s).href);break}if(f.existsSync(p.join(d,'.git')))break;d=u}"`
  );
}
const legacyMarker = '<!-- loadwise:agent-command -->';
isolateHistory();

interface Project {
  root: string;
  home: string;
}

interface ProjectOptions {
  installed?: boolean;
  folders?: string[];
}

function installedProject(context: TestContext, { installed = true, folders = [] }: ProjectOptions = {}): Project {
  const root = tempDirectory(context, 'loadwise-integrations-');
  const home = tempDirectory(context, 'loadwise-home-');
  fs.writeFileSync(path.join(root, 'package.json'), '{}');
  for (const folder of folders) fs.mkdirSync(path.join(root, folder), { recursive: true });
  if (installed) {
    for (const script of [hookScript, portableCli]) {
      fs.mkdirSync(path.dirname(path.join(root, script)), { recursive: true });
      fs.writeFileSync(path.join(root, script), 'console.log(JSON.stringify(process.argv.slice(2)));\n');
    }
  }
  return { root, home };
}

function initWithEnv({ root, home }: Project, extraEnv: NodeJS.ProcessEnv, ...args: string[]) {
  const env: NodeJS.ProcessEnv = { ...process.env, HOME: home, USERPROFILE: home };
  delete env.CLINE_MCP_SETTINGS_PATH;
  return spawnSync(process.execPath, [bin, 'agent', 'init', ...args], {
    cwd: root,
    encoding: 'utf8',
    env: { ...env, ...extraEnv },
  });
}

function init(project: Project, ...args: string[]) {
  return initWithEnv(project, {}, ...args);
}

function readJson(root: string, file: string) {
  return JSON.parse(fs.readFileSync(path.join(root, file), 'utf8'));
}

function read(root: string, file: string) {
  return fs.readFileSync(path.join(root, file), 'utf8');
}

function snapshot(root: string, files: string[]) {
  return files.map((file) => read(root, file));
}

// The command and arguments `agent mcp --print-config` prints for this project.
function printedServer(project: Project) {
  const result = spawnSync(process.execPath, [bin, 'agent', 'mcp', project.root, '--print-config'], {
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  const { command, args } = JSON.parse(result.stdout);
  return { command, args: [...args.slice(0, -1), project.root] };
}

// Reads `[mcp_servers.loadwise]` from the generated TOML; its values are JSON-compatible strings and arrays.
function tomlServer(text: string) {
  const table = /^\[mcp_servers\.loadwise\]\n((?:.+\n?)*)/m.exec(text)?.[1] ?? '';
  return Object.fromEntries(
    table
      .trim()
      .split('\n')
      .map((line) => {
        const [key, value] = line.split(/ = (.*)/s);
        return [key, JSON.parse(value)];
      }),
  );
}

const allTools = ['.gemini', '.codex', '.cursor', '.devin'];

test('agent init registers the Claude Code hook and MCP server, idempotently', (context) => {
  const project = installedProject(context);
  const { root } = project;
  const first = init(project);
  assert.equal(first.status, 0, first.stderr);
  assert.match(first.stdout, /settings\.json: Claude Code PostToolUse hook/);
  assert.match(first.stdout, /Configured: Claude Code \(hook, MCP\)\./);
  assert.match(first.stdout, /Not detected, add with: .*Codex \(--tools codex\).*Cline \(--tools cline\)/);

  assert.deepEqual(readJson(root, '.claude/settings.json'), {
    hooks: {
      PostToolUse: [
        {
          matcher: 'Edit|Write|MultiEdit',
          hooks: [
            {
              type: 'command',
              command: expectedLauncher('claude'),
              timeout: 30,
            },
          ],
        },
      ],
    },
  });
  assert.deepEqual(readJson(root, '.mcp.json'), {
    mcpServers: { loadwise: { type: 'stdio', ...portableServer } },
  });
  for (const folder of allTools) assert.equal(fs.existsSync(path.join(root, folder)), false, folder);

  const files = ['.claude/settings.json', '.mcp.json'];
  const before = snapshot(root, files);
  const second = init(project);
  assert.equal(second.status, 0, second.stderr);
  assert.doesNotMatch(second.stdout, /Wrote .*(settings|mcp)/);
  assert.deepEqual(snapshot(root, files), before);
});

test('detected tools get the same hook script and an identical MCP command in their documented files', (context) => {
  const project = installedProject(context, { folders: allTools });
  const { root } = project;
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);

  const gemini = readJson(root, '.gemini/settings.json');
  assert.deepEqual(gemini.hooks.AfterTool, [
    {
      matcher: 'write_file|replace',
      hooks: [
        { name: 'loadwise', type: 'command', command: gemini.hooks.AfterTool[0].hooks[0].command, timeout: 30_000 },
      ],
    },
  ]);
  assert.deepEqual(readJson(root, '.codex/hooks.json'), {
    hooks: {
      PostToolUse: [
        {
          matcher: 'Edit|Write',
          hooks: [
            {
              type: 'command',
              command: readJson(root, '.codex/hooks.json').hooks.PostToolUse[0].hooks[0].command,
              timeout: 30,
            },
          ],
        },
      ],
    },
  });

  const launches = [
    readJson(root, '.mcp.json').mcpServers.loadwise,
    gemini.mcpServers.loadwise,
    readJson(root, '.devin/mcp_config.json').mcpServers.loadwise,
  ];
  for (const launch of launches) assert.deepEqual({ command: launch.command, args: launch.args }, portableServer);
  const cursor = readJson(root, '.cursor/mcp.json').mcpServers.loadwise;
  assert.deepEqual({ command: cursor.command, args: cursor.args }, cursorServer);
  // Codex starts servers from its session folder, so its entry walks up to the install instead of using a path.
  const codex = tomlServer(read(root, '.codex/config.toml'));
  assert.equal(codex.command, 'node');
  assert.equal(codex.args[0], '-e');
  assert.doesNotMatch(read(root, '.mcp.json') + read(root, '.codex/config.toml'), /[A-Za-z]:[/\\]/);

  const files = ['.gemini/settings.json', '.codex/hooks.json', '.codex/config.toml', '.cursor/mcp.json'];
  const before = snapshot(root, files);
  assert.equal(init(project).status, 0);
  assert.deepEqual(snapshot(root, files), before);
});

test('--tools adds a tool without its folder, and --global writes the Cline CLI settings', (context) => {
  const project = installedProject(context);
  const result = init(project, '--tools', 'codex', '--global');
  assert.equal(result.status, 0, result.stderr);
  assert.ok(fs.existsSync(path.join(project.root, '.codex/hooks.json')));
  assert.equal(fs.existsSync(path.join(project.root, '.gemini')), false);
  const cline = readJson(project.home, '.cline/data/settings/cline_mcp_settings.json');
  assert.deepEqual(cline.mcpServers.loadwise, printedServer(project));
  assert.equal(init(project, '--tools', 'vim').status, 2);
});

test('agent init merges into existing files and removal keeps their other entries and indentation', (context) => {
  const project = installedProject(context, { folders: ['.codex', '.cursor'] });
  const { root } = project;
  const otherHook = { matcher: 'Bash', hooks: [{ type: 'command', command: 'echo hi' }] };
  fs.mkdirSync(path.join(root, '.claude'));
  fs.writeFileSync(
    path.join(root, '.claude/settings.json'),
    JSON.stringify({ permissions: { allow: ['Bash(ls)'] }, hooks: { PostToolUse: [otherHook] } }, null, 4) + '\n',
  );
  fs.writeFileSync(path.join(root, '.cursor/mcp.json'), JSON.stringify({ mcpServers: { other: { command: 'x' } } }));
  const codexConfig = 'model = "gpt-test"\n\n[mcp_servers.other]\ncommand = "other"\n';
  fs.writeFileSync(path.join(root, '.codex/config.toml'), codexConfig);
  assert.equal(init(project).status, 0);

  const settingsText = read(root, '.claude/settings.json');
  assert.match(settingsText, /^ {4}"permissions"/m);
  const settings = JSON.parse(settingsText);
  assert.deepEqual(settings.hooks.PostToolUse[0], otherHook);
  assert.equal(settings.hooks.PostToolUse[1].hooks[0].command.includes(hookScript), true);
  assert.deepEqual(readJson(root, '.cursor/mcp.json').mcpServers.other, { command: 'x' });
  assert.ok(read(root, '.codex/config.toml').startsWith(codexConfig + '\n[mcp_servers.loadwise]\n'));

  const removal = init(project, '--edit-hooks', 'off', '--mcp', 'off');
  assert.equal(removal.status, 0, removal.stderr);
  assert.deepEqual(readJson(root, '.claude/settings.json'), {
    permissions: { allow: ['Bash(ls)'] },
    hooks: { PostToolUse: [otherHook] },
  });
  assert.deepEqual(readJson(root, '.cursor/mcp.json'), { mcpServers: { other: { command: 'x' } } });
  assert.equal(read(root, '.codex/config.toml'), codexConfig);
  assert.equal(fs.existsSync(path.join(root, '.codex/hooks.json')), false);
  assert.deepEqual(readJson(root, '.mcp.json'), { mcpServers: {} });
});

test('agent init leaves invalid JSON untouched and warns', (context) => {
  const project = installedProject(context, { folders: ['.gemini'] });
  const { root } = project;
  const invalid = '{ "mcpServers": { // comment\n';
  fs.writeFileSync(path.join(root, '.mcp.json'), invalid);
  fs.writeFileSync(path.join(root, '.gemini/settings.json'), '[]');
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /Skipped .*\.mcp\.json: it could not be parsed as JSON \(comments are not supported\)/);
  assert.match(result.stderr, /Skipped .*settings\.json: it is not a JSON object; left unchanged/);
  assert.equal(read(root, '.mcp.json'), invalid);
  assert.equal(read(root, '.gemini/settings.json'), '[]');
  assert.ok(fs.existsSync(path.join(root, '.claude/settings.json')));
});

test('agent init honours --no-edit-hooks and --no-mcp and rejects conflicting flags', (context) => {
  const project = installedProject(context);
  const { root } = project;
  assert.equal(init(project, '--no-edit-hooks').status, 0);
  assert.equal(fs.existsSync(path.join(root, '.claude')), false);
  assert.ok(fs.existsSync(path.join(root, '.mcp.json')));

  const other = installedProject(context);
  assert.equal(init(other, '--no-mcp').status, 0);
  assert.equal(fs.existsSync(path.join(other.root, '.mcp.json')), false);
  assert.ok(fs.existsSync(path.join(other.root, '.claude/settings.json')));

  for (const args of [
    ['--edit-hooks', 'maybe'],
    ['--edit-hooks', 'off', '--no-edit-hooks'],
    ['--print-config', '--no-mcp'],
  ])
    assert.equal(init(project, ...args).status, 2, args.join(' '));
});

test('agent init skips the Claude Code hook while the removed plugin is still enabled', (context) => {
  const project = installedProject(context);
  const userSettings = path.join(project.home, '.claude/settings.json');
  fs.mkdirSync(path.dirname(userSettings), { recursive: true });
  fs.writeFileSync(userSettings, JSON.stringify({ enabledPlugins: { 'loadwise@loadwise': true } }));
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /\/plugin uninstall loadwise/);
  assert.equal(fs.existsSync(path.join(project.root, '.claude')), false);
  assert.ok(fs.existsSync(path.join(project.root, '.mcp.json')));
  assert.match(result.stdout, /Configured: Claude Code \(MCP\)\./);
});

test('agent init without a local install explains how to enable the integrations', (context) => {
  const project = installedProject(context, { installed: false });
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /npm install --save-dev loadwise/);
  assert.equal(fs.existsSync(path.join(project.root, '.claude')), false);
  assert.equal(fs.existsSync(path.join(project.root, '.mcp.json')), false);
});

test('agent init --no-edit-hooks checks only the MCP CLI and leaves existing hooks alone', (context) => {
  const project = installedProject(context, { installed: false, folders: ['.claude'] });
  const settings = path.join(project.root, '.claude/settings.json');
  fs.writeFileSync(settings, '{"hooks":{}}');
  const missing = init(project, '--no-edit-hooks');
  assert.equal(missing.status, 0, missing.stderr);
  assert.match(missing.stderr, /npm install --save-dev loadwise/);
  assert.equal(fs.existsSync(path.join(project.root, '.mcp.json')), false);
  const cli = path.join(project.root, portableCli);
  fs.mkdirSync(path.dirname(cli), { recursive: true });
  fs.writeFileSync(cli, '');
  const configured = init(project, '--no-edit-hooks');
  assert.equal(configured.status, 0, configured.stderr);
  assert.doesNotMatch(configured.stderr, /Install loadwise/);
  assert.deepEqual(readJson(project.root, '.mcp.json').mcpServers.loadwise.args, portableServer.args);
  assert.equal(fs.readFileSync(settings, 'utf8'), '{"hooks":{}}');
});

test('the hook command finds the install from a subfolder, passes the tool name and stays silent before install', (context) => {
  const project = installedProject(context, { folders: ['.gemini'] });
  const { root } = project;
  assert.equal(init(project).status, 0);
  const commandFor = (file: string): string => {
    const hooks: Record<string, { hooks: { command: string }[] }[]> = readJson(root, file).hooks;
    return Object.values(hooks)[0][0].hooks[0].command;
  };
  const subfolder = path.join(root, 'packages', 'app');
  fs.mkdirSync(subfolder, { recursive: true });
  const env = { ...process.env, CLAUDE_PROJECT_DIR: '' };
  for (const [file, tool] of [
    ['.claude/settings.json', 'claude'],
    ['.gemini/settings.json', 'gemini'],
  ]) {
    const run = spawnSync(commandFor(file), { cwd: subfolder, shell: true, encoding: 'utf8', env });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.stdout.trim(), JSON.stringify([tool]));
  }
  fs.mkdirSync(path.join(subfolder, '.git'));
  const nested = spawnSync(commandFor('.claude/settings.json'), { cwd: subfolder, shell: true, encoding: 'utf8', env });
  assert.equal(nested.status, 0, nested.stderr);
  assert.equal(nested.stdout, '');
  fs.rmSync(path.join(root, 'node_modules'), { recursive: true });
  const missing = spawnSync(commandFor('.claude/settings.json'), {
    cwd: subfolder,
    shell: true,
    encoding: 'utf8',
    env,
  });
  assert.equal(missing.status, 0);
  assert.equal(missing.stdout + missing.stderr, '');
});

test('a hoisted install above the project root counts as installed and the MCP path points at it', (context) => {
  const project = installedProject(context);
  const workspace = path.join(project.root, 'packages', 'app');
  fs.mkdirSync(workspace, { recursive: true });
  fs.writeFileSync(path.join(workspace, 'package.json'), '{}');
  const result = init({ ...project, root: workspace });
  assert.equal(result.status, 0, result.stderr);
  assert.doesNotMatch(result.stderr, /Install loadwise/);
  assert.deepEqual(readJson(workspace, '.mcp.json').mcpServers.loadwise.args, [`../../${portableCli}`, 'agent', 'mcp']);
});

test('--edit-hooks off removes the old /loadwise command by marker or description and keeps a user-written one', (context) => {
  const project = installedProject(context);
  const { root } = project;
  const commandFile = path.join(root, '.claude/commands/loadwise.md');
  fs.mkdirSync(path.dirname(commandFile), { recursive: true });
  for (const content of [
    `older version\n${legacyMarker}\n`,
    '---\ndescription: Check a project or fix its Loadwise findings in this session\n---\nbody\n',
  ]) {
    fs.writeFileSync(commandFile, content);
    assert.equal(init(project, '--edit-hooks', 'off').status, 0);
    assert.equal(fs.existsSync(commandFile), false);
  }

  fs.writeFileSync(commandFile, 'my own command\n');
  assert.equal(init(project).status, 0);
  const kept = init(project, '--edit-hooks', 'off');
  assert.equal(kept.status, 0);
  assert.equal(read(root, '.claude/commands/loadwise.md'), 'my own command\n');
  assert.match(kept.stderr, /Left .*loadwise\.md/);
});

test('removal works after loadwise is uninstalled, while setup still asks for the install', (context) => {
  const project = installedProject(context);
  const { root } = project;
  assert.equal(init(project).status, 0);
  fs.rmSync(path.join(root, 'node_modules'), { recursive: true });

  const removal = init(project, '--edit-hooks', 'off');
  assert.equal(removal.status, 0, removal.stderr);
  assert.match(removal.stderr, /npm install --save-dev loadwise/);
  assert.equal(fs.existsSync(path.join(root, '.claude/settings.json')), false);
  assert.ok(fs.existsSync(path.join(root, '.mcp.json')));

  assert.equal(init(project, '--no-edit-hooks', '--mcp', 'off').status, 0);
  assert.deepEqual(readJson(root, '.mcp.json'), { mcpServers: {} });
});

test('the Codex TOML edit ignores a table header inside a multi-line string', (context) => {
  const project = installedProject(context, { folders: ['.codex'] });
  const { root } = project;
  const config = 'developer_instructions = """\n[mcp_servers.loadwise]\n"""\napproval_policy = "on-request"\n';
  fs.writeFileSync(path.join(root, '.codex/config.toml'), config);
  assert.equal(init(project).status, 0);
  const written = read(root, '.codex/config.toml');
  assert.ok(written.startsWith(config + '\n[mcp_servers.loadwise]\ncommand = "node"'), written);

  assert.equal(init(project, '--mcp', 'off').status, 0);
  assert.equal(read(root, '.codex/config.toml'), config);
});

const everyTool = ['.gemini', '.codex', '.cursor', '.devin', '.clinerules', '.cline', '.github/hooks'];
// The hook command each tool's file holds, by file, so one test can run them all.
const hookFiles: { file: string; tool: string; read: (value: ReturnType<typeof readJson>) => string }[] = [
  { file: '.claude/settings.json', tool: 'claude', read: (v) => v.hooks.PostToolUse[0].hooks[0].command },
  { file: '.gemini/settings.json', tool: 'gemini', read: (v) => v.hooks.AfterTool[0].hooks[0].command },
  { file: '.codex/hooks.json', tool: 'codex', read: (v) => v.hooks.PostToolUse[0].hooks[0].command },
  { file: '.github/hooks/loadwise.json', tool: 'copilot', read: (v) => v.hooks.postToolUse[0].bash },
  { file: '.cursor/hooks.json', tool: 'cursor', read: (v) => v.hooks.postToolUse[0].command },
  { file: '.devin/hooks.v1.json', tool: 'devin', read: (v) => v.PostToolUse[0].hooks[0].command },
];

test('every supported tool gets a hook and an MCP server from one agent init', (context) => {
  const project = installedProject(context, { folders: everyTool });
  const { root } = project;
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /Configured: .*Claude Code \(hook, MCP\).*GitHub Copilot \(hook\).*Cline \(hook\)/);

  const copilot = readJson(root, '.github/hooks/loadwise.json');
  assert.equal(copilot.version, 1);
  assert.equal(copilot.hooks.postToolUse[0].matcher, 'edit|create');
  assert.equal(copilot.hooks.postToolUse[0].bash, copilot.hooks.postToolUse[0].powershell);
  assert.equal(copilot.hooks.postToolUse[0].timeoutSec, 30);
  const cursorHooks = readJson(root, '.cursor/hooks.json');
  assert.equal(cursorHooks.version, 1);
  assert.equal(cursorHooks.hooks.postToolUse[0].matcher, 'Write');
  assert.deepEqual(Object.keys(readJson(root, '.devin/hooks.v1.json')), ['PostToolUse']);
  assert.equal(readJson(root, '.devin/hooks.v1.json').PostToolUse[0].matcher, 'write|edit|apply_patch');

  for (const script of ['.cline/hooks/PostToolUse.sh', '.clinerules/hooks/PostToolUse']) {
    const text = read(root, script);
    assert.match(text, /^#!\/bin\/sh\n# loadwise:agent-hook/);
    assert.ok(text.includes(hookScript));
    if (process.platform !== 'win32') assert.equal(fs.statSync(path.join(root, script)).mode & 0o111, 0o111);
  }
  assert.match(read(root, '.clinerules/hooks/PostToolUse'), /cancel/);

  // Cline's only MCP file is the user-level one, written only with --global.
  assert.equal(fs.existsSync(path.join(project.home, '.cline')), false);

  const files = [...hookFiles.map(({ file }) => file), '.clinerules/hooks/PostToolUse', '.cursor/mcp.json'];
  const before = snapshot(root, files);
  assert.equal(init(project).status, 0);
  assert.deepEqual(snapshot(root, files), before);
});

test('each tool hook command runs the installed script in its own mode, from a subfolder', (context) => {
  const project = installedProject(context, { folders: everyTool });
  const { root } = project;
  assert.equal(init(project).status, 0);
  const subfolder = path.join(root, 'packages', 'app');
  fs.mkdirSync(subfolder, { recursive: true });
  const env = { ...process.env, CLAUDE_PROJECT_DIR: '' };
  for (const { file, tool, read: commandOf } of hookFiles) {
    const run = spawnSync(commandOf(readJson(root, file)), { cwd: subfolder, shell: true, encoding: 'utf8', env });
    assert.equal(run.status, 0, `${tool}: ${run.stderr}`);
    assert.equal(run.stdout.trim(), JSON.stringify([tool]), tool);
  }
  if (process.platform === 'win32') return;
  for (const [script, mode] of [
    ['.cline/hooks/PostToolUse.sh', 'cline-cli'],
    ['.clinerules/hooks/PostToolUse', 'cline'],
  ]) {
    const run = spawnSync(path.join(root, script), { cwd: subfolder, encoding: 'utf8', env });
    assert.equal(run.status, 0, run.stderr);
    assert.ok(run.stdout.includes(mode), run.stdout);
  }
});

test('the Copilot hook command also runs under Windows PowerShell and every tool removes cleanly', (context) => {
  const project = installedProject(context, { folders: everyTool });
  const { root } = project;
  assert.equal(init(project, '--global').status, 0);
  if (process.platform === 'win32') {
    const command = readJson(root, '.github/hooks/loadwise.json').hooks.postToolUse[0].powershell;
    const run = spawnSync('powershell.exe', ['-NoProfile', '-Command', command], {
      cwd: path.join(root, '.github'),
      encoding: 'utf8',
    });
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.stdout.trim(), JSON.stringify(['copilot']));
  }

  const removal = init(project, '--edit-hooks', 'off', '--mcp', 'off', '--global');
  assert.equal(removal.status, 0, removal.stderr);
  for (const removed of [
    '.github/hooks/loadwise.json',
    '.cursor/hooks.json',
    '.devin/hooks.v1.json',
    '.cline/hooks/PostToolUse.sh',
    '.clinerules/hooks/PostToolUse',
    '.claude/settings.json',
  ])
    assert.equal(fs.existsSync(path.join(root, removed)), false, removed);
  assert.deepEqual(readJson(root, '.mcp.json'), { mcpServers: {} });
  assert.deepEqual(readJson(project.home, '.cline/data/settings/cline_mcp_settings.json'), { mcpServers: {} });
});

test('removal keeps other Copilot and Devin hooks and a user-written Cline script', (context) => {
  const project = installedProject(context, { folders: everyTool });
  const { root } = project;
  const otherCopilot = { type: 'command', bash: 'echo hi' };
  fs.writeFileSync(
    path.join(root, '.github/hooks/loadwise.json'),
    JSON.stringify({ version: 1, hooks: { postToolUse: [otherCopilot] } }),
  );
  const otherDevin = { matcher: 'Bash', hooks: [{ type: 'command', command: 'echo hi' }] };
  fs.writeFileSync(path.join(root, '.devin/hooks.v1.json'), JSON.stringify({ PostToolUse: [otherDevin] }));
  fs.mkdirSync(path.join(root, '.clinerules/hooks'), { recursive: true });
  fs.writeFileSync(path.join(root, '.clinerules/hooks/PostToolUse'), '#!/bin/sh\necho mine\n');
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /Left .*PostToolUse in place/);
  assert.equal(read(root, '.clinerules/hooks/PostToolUse'), '#!/bin/sh\necho mine\n');
  assert.equal(readJson(root, '.github/hooks/loadwise.json').hooks.postToolUse.length, 2);
  assert.equal(readJson(root, '.devin/hooks.v1.json').PostToolUse.length, 2);

  assert.equal(init(project, '--edit-hooks', 'off').status, 0);
  assert.deepEqual(readJson(root, '.github/hooks/loadwise.json'), {
    version: 1,
    hooks: { postToolUse: [otherCopilot] },
  });
  assert.deepEqual(readJson(root, '.devin/hooks.v1.json'), { PostToolUse: [otherDevin] });
  assert.equal(read(root, '.clinerules/hooks/PostToolUse'), '#!/bin/sh\necho mine\n');
});

test(
  'on Windows, agent init names the Git index change it makes for a tracked Cline script',
  { skip: process.platform !== 'win32' },
  (context) => {
    const project = installedProject(context, { folders: ['.clinerules'] });
    const { root } = project;
    const script = '.clinerules/hooks/PostToolUse';
    const git = (...args: string[]) => spawnSync('git', args, { cwd: root, encoding: 'utf8' });
    assert.equal(git('init', '-q').status, 0);
    const untracked = init(project);
    assert.equal(untracked.status, 0, untracked.stderr);
    assert.ok(untracked.stdout.includes(`git add --chmod=+x ${script}`), untracked.stdout);
    assert.equal(git('add', '--', script).status, 0);
    fs.appendFileSync(path.join(root, script), '# stale\n');

    const tracked = init(project);
    assert.equal(tracked.status, 0, tracked.stderr);
    assert.ok(tracked.stdout.includes(`Changed the Git index: marked ${script} executable`), tracked.stdout);
    assert.match(git('ls-files', '--stage', '--', script).stdout, /^100755 /);
  },
);

test('the Codex MCP entry finds the installed CLI from a session folder below the project root', (context) => {
  const project = installedProject(context, { folders: ['.codex'] });
  const { root } = project;
  assert.equal(init(project).status, 0);
  const { args } = tomlServer(read(root, '.codex/config.toml'));
  const subfolder = path.join(root, 'packages', 'app');
  fs.mkdirSync(subfolder, { recursive: true });
  const run = spawnSync(process.execPath, args, { cwd: subfolder, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr);
  assert.equal(run.stdout.trim(), JSON.stringify(['agent', 'mcp']));
});

test('a single-file .clinerules is skipped with a warning instead of crashing init or removal', (context) => {
  const project = installedProject(context);
  const { root } = project;
  fs.writeFileSync(path.join(root, '.clinerules'), 'my rules\n');
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /Skipped \.clinerules[/\\]hooks[/\\]PostToolUse/);
  assert.equal(read(root, '.clinerules'), 'my rules\n');
  assert.ok(fs.existsSync(path.join(root, '.cline/hooks/PostToolUse.sh')));
  const removal = init(project, '--edit-hooks', 'off', '--mcp', 'off');
  assert.equal(removal.status, 0, removal.stderr);
  assert.equal(read(root, '.clinerules'), 'my rules\n');
});

test('a Cline hook script keeps its executable bit in git on every platform', (context) => {
  const project = installedProject(context, { folders: ['.cline'] });
  const { root } = project;
  spawnSync('git', ['init', '-q'], { cwd: root });
  const first = init(project);
  assert.equal(first.status, 0, first.stderr);
  const script = '.cline/hooks/PostToolUse.sh';
  if (process.platform !== 'win32') {
    assert.equal(fs.statSync(path.join(root, script)).mode & 0o111, 0o111);
    return;
  }
  // Not tracked yet: the exact command to run is printed.
  assert.match(first.stdout, /git add --chmod=\+x \.cline\/hooks\/PostToolUse\.sh/);
  spawnSync('git', ['add', '--', script], { cwd: root });
  fs.rmSync(path.join(root, script));
  assert.equal(init(project).status, 0);
  const staged = spawnSync('git', ['ls-files', '-s', '--', script], { cwd: root, encoding: 'utf8' });
  assert.match(staged.stdout, /^100755 /);
});

test('--mcp off --global removes the Cline entry only when it points at this project', (context) => {
  const first = installedProject(context, { folders: ['.clinerules'] });
  const second = installedProject(context, { folders: ['.clinerules'] });
  const sharedHome = { ...second, home: first.home };
  const settings = '.cline/data/settings/cline_mcp_settings.json';
  assert.equal(init(first, '--global').status, 0);
  assert.equal(init(first, '--mcp', 'off', '--global').status, 0);
  assert.equal(init(sharedHome, '--global').status, 0);
  assert.equal(readJson(first.home, settings).mcpServers.loadwise.args.at(-1), second.root);

  const other = init(first, '--mcp', 'off', '--global');
  assert.match(other.stderr, /points at another project/);
  assert.ok(fs.existsSync(path.join(first.home, settings)));
  assert.equal(init(sharedHome, '--mcp', 'off', '--global').status, 0);
  assert.deepEqual(readJson(first.home, settings), { mcpServers: {} });
});

test('a detected Cline gets its home-folder MCP file only with --global, and --mcp off removes it without --global', (context) => {
  const project = installedProject(context, { folders: ['.clinerules'] });
  const settings = '.cline/data/settings/cline_mcp_settings.json';
  assert.equal(init(project, '--tools', 'cline').status, 0);
  assert.equal(fs.existsSync(path.join(project.home, settings)), false);
  assert.equal(init(project, '--global').status, 0);
  assert.deepEqual(readJson(project.home, settings).mcpServers.loadwise, printedServer(project));
  const removal = init(project, '--mcp', 'off');
  assert.equal(removal.status, 0, removal.stderr);
  assert.deepEqual(readJson(project.home, settings), { mcpServers: {} });
});

test('--tools is validated before any file is written, and a BOM does not make JSON invalid', (context) => {
  const project = installedProject(context);
  const { root } = project;
  assert.equal(init(project, '--tools', 'vim').status, 2);
  assert.equal(fs.existsSync(path.join(root, 'AGENTS.md')), false);

  fs.writeFileSync(path.join(root, '.mcp.json'), '﻿' + JSON.stringify({ mcpServers: { other: { command: 'x' } } }));
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.doesNotMatch(result.stderr, /Skipped .*\.mcp\.json/);
  assert.deepEqual(readJson(root, '.mcp.json').mcpServers.other, { command: 'x' });
  assert.ok(readJson(root, '.mcp.json').mcpServers.loadwise);
});

test('an outdated Devin hook group is replaced instead of deleting the file', (context) => {
  const project = installedProject(context, { folders: ['.devin'] });
  const { root } = project;
  const outdated = { matcher: 'write', hooks: [{ type: 'command', command: `node old/${hookScript}` }] };
  fs.writeFileSync(path.join(root, '.devin/hooks.v1.json'), JSON.stringify({ PostToolUse: [outdated] }));
  assert.equal(init(project).status, 0);
  const groups = readJson(root, '.devin/hooks.v1.json').PostToolUse;
  assert.equal(groups.length, 1);
  assert.equal(groups[0].matcher, 'write|edit|apply_patch');
  assert.ok(groups[0].hooks[0].command.includes(hookScript));
  assert.notEqual(groups[0].hooks[0].command, outdated.hooks[0].command);
});

test('setup keeps a Cline entry that points at another project and warns', (context) => {
  const first = installedProject(context, { folders: ['.clinerules'] });
  const second = installedProject(context, { folders: ['.clinerules'] });
  const sharedHome = { ...second, home: first.home };
  const settings = '.cline/data/settings/cline_mcp_settings.json';
  assert.equal(init(first, '--global').status, 0);
  const before = read(first.home, settings);
  const result = init(sharedHome, '--global');
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /points at another project/);
  assert.equal(read(first.home, settings), before);
  assert.equal(readJson(first.home, settings).mcpServers.loadwise.args.at(-1), first.root);
  assert.equal(init(first, '--global').status, 0);
  assert.equal(read(first.home, settings), before);
});

for (const [name, config] of [
  ['an escaped quoted key', '[mcp_servers."load\\u0077ise"]\ncommand = "mine"\n'],
  ['a quoted server name', '[mcp_servers."loadwise"]\ncommand = "mine"\n'],
  ['a server key in the parent table', '[mcp_servers]\nloadwise.command = "mine"\n'],
  ['an inline mcp_servers assignment', 'mcp_servers = { other = { command = "x" } }\n'],
  ['a dotted mcp_servers key', 'mcp_servers.other.command = "x"\n'],
]) {
  test(`the Codex TOML edit leaves a file with ${name} unchanged`, (context) => {
    const project = installedProject(context, { folders: ['.codex'] });
    const { root } = project;
    fs.writeFileSync(path.join(root, '.codex/config.toml'), config);
    const result = init(project);
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stderr, /Skipped .*config\.toml/);
    assert.equal(read(root, '.codex/config.toml'), config);
  });
}

test('--mcp off keeps a user-created MCP file and its remaining mcpServers object', (context) => {
  const project = installedProject(context, { folders: ['.cursor'] });
  const { root } = project;
  fs.writeFileSync(path.join(root, '.cursor/mcp.json'), '{ "mcpServers": {} }\n');
  assert.equal(init(project).status, 0);
  assert.ok(readJson(root, '.cursor/mcp.json').mcpServers.loadwise);
  assert.equal(init(project, '--mcp', 'off').status, 0);
  assert.deepEqual(readJson(root, '.cursor/mcp.json'), { mcpServers: {} });
});

test('a malformed hooks or mcpServers value is left untouched with a warning naming the file and key', (context) => {
  const project = installedProject(context, { folders: ['.cursor', '.gemini'] });
  const { root } = project;
  const files = {
    '.claude/settings.json': '{ "hooks": [] }\n',
    '.mcp.json': '{ "mcpServers": "mine" }\n',
    '.cursor/hooks.json': '{ "version": 1, "hooks": { "postToolUse": "mine" } }\n',
  };
  fs.mkdirSync(path.join(root, '.claude'));
  for (const [file, text] of Object.entries(files)) fs.writeFileSync(path.join(root, file), text);
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  for (const [file, text] of Object.entries(files)) assert.equal(read(root, file), text, file);
  assert.match(result.stderr, /Skipped .*settings\.json: its "hooks" value has an unexpected type; left unchanged/);
  assert.match(result.stderr, /Skipped .*\.mcp\.json: its "mcpServers" value has an unexpected type/);
  assert.match(result.stderr, /Skipped .*hooks\.json: its "postToolUse" value has an unexpected type/);
  assert.ok(readJson(root, '.gemini/settings.json').mcpServers.loadwise);
});

test('the Codex TOML edit keeps CRLF line endings and is idempotent in a CRLF file', (context) => {
  const project = installedProject(context, { folders: ['.codex'] });
  const { root } = project;
  const config = '# loadwise settings\r\nmodel = "gpt-test"\r\nnotes = "loadwise # test"\r\n';
  fs.writeFileSync(path.join(root, '.codex/config.toml'), config);
  assert.equal(init(project).status, 0);
  const written = read(root, '.codex/config.toml');
  assert.ok(written.startsWith(config + '\r\n[mcp_servers.loadwise]\r\n'), written);
  assert.doesNotMatch(written, /[^\r]\n/);
  const again = init(project);
  assert.doesNotMatch(again.stdout, /config\.toml/);
  assert.equal(read(root, '.codex/config.toml'), written);
  assert.equal(init(project, '--mcp', 'off').status, 0);
  assert.equal(read(root, '.codex/config.toml'), config);
});

test('--mcp off keeps the Codex config.toml when the loadwise table was its only content', (context) => {
  const project = installedProject(context, { folders: ['.codex'] });
  const { root } = project;
  assert.equal(init(project).status, 0);
  assert.match(read(root, '.codex/config.toml'), /^\[mcp_servers\.loadwise\]\n/);
  assert.equal(init(project, '--mcp', 'off').status, 0);
  assert.equal(read(root, '.codex/config.toml'), '');
});

test('--mcp off keeps comments and other Codex tables byte-for-byte', (context) => {
  const project = installedProject(context, { folders: ['.codex'] });
  const { root } = project;
  const config = '# my settings\nmodel = "gpt-test" # inline\n\n[mcp_servers.other]\n# keep me\ncommand = "other"\n';
  fs.writeFileSync(path.join(root, '.codex/config.toml'), config);
  assert.equal(init(project).status, 0);
  assert.equal(init(project, '--mcp', 'off').status, 0);
  assert.equal(read(root, '.codex/config.toml'), config);

  const commentOnly = '# only a comment\n';
  fs.writeFileSync(path.join(root, '.codex/config.toml'), commentOnly);
  assert.equal(init(project).status, 0);
  assert.equal(init(project, '--mcp', 'off').status, 0);
  assert.equal(read(root, '.codex/config.toml'), commentOnly);
});

test('CLINE_MCP_SETTINGS_PATH is used only when it is an absolute path', (context) => {
  const project = installedProject(context, { folders: ['.clinerules'] });
  const settings = '.cline/data/settings/cline_mcp_settings.json';
  const custom = path.join(project.home, 'custom', 'cline.json');
  assert.equal(initWithEnv(project, { CLINE_MCP_SETTINGS_PATH: custom }, '--global').status, 0);
  assert.ok(readJson(project.home, 'custom/cline.json').mcpServers.loadwise);
  for (const override of ['', 'relative/cline.json']) {
    const result = initWithEnv(project, { CLINE_MCP_SETTINGS_PATH: override }, '--global');
    assert.equal(result.status, 0, result.stderr);
    assert.equal(/Ignored CLINE_MCP_SETTINGS_PATH/.test(result.stderr), override !== '', result.stderr);
    assert.ok(readJson(project.home, settings).mcpServers.loadwise);
  }
  assert.equal(fs.existsSync(path.join(project.root, 'relative')), false);
});

test(
  'on Windows the Cline entry matches this project whatever the drive-letter case',
  { skip: process.platform !== 'win32' },
  (context) => {
    const project = installedProject(context, { folders: ['.clinerules'] });
    const settings = '.cline/data/settings/cline_mcp_settings.json';
    assert.equal(init(project, '--global').status, 0);
    const value = readJson(project.home, settings);
    const args: string[] = value.mcpServers.loadwise.args;
    const directory = args[args.length - 1];
    const drive = directory[0];
    const flipped = drive === drive.toUpperCase() ? drive.toLowerCase() : drive.toUpperCase();
    args[args.length - 1] = flipped + directory.slice(1);
    fs.writeFileSync(path.join(project.home, settings), JSON.stringify(value));
    const removal = init(project, '--mcp', 'off', '--global');
    assert.doesNotMatch(removal.stderr, /points at another project/);
    assert.deepEqual(readJson(project.home, settings), { mcpServers: {} });
  },
);

test('agent init keeps the CRLF endings of an existing JSON settings file', (context) => {
  const project = installedProject(context, { folders: ['.cursor'] });
  const file = path.join(project.root, '.cursor/mcp.json');
  fs.writeFileSync(file, '{\r\n  "mcpServers": {\r\n    "other": { "command": "x" }\r\n  }\r\n}\r\n');
  assert.equal(init(project).status, 0);
  const written = fs.readFileSync(file, 'utf8');
  assert.doesNotMatch(written, /(?<!\r)\n/);
  assert.ok(JSON.parse(written).mcpServers.loadwise);
});

test('a settings file that is not UTF-8 is skipped byte for byte', (context) => {
  const project = installedProject(context, { folders: ['.claude', '.codex'] });
  const settings = Buffer.from('{"note":"café"}', 'latin1');
  const toml = Buffer.from('# café\n', 'latin1');
  fs.writeFileSync(path.join(project.root, '.claude/settings.json'), settings);
  fs.writeFileSync(path.join(project.root, '.codex/config.toml'), toml);
  const result = init(project);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stderr, /settings\.json: it is not UTF-8 text/);
  assert.match(result.stderr, /config\.toml: it is not UTF-8 text/);
  assert.deepEqual(fs.readFileSync(path.join(project.root, '.claude/settings.json')), settings);
  assert.deepEqual(fs.readFileSync(path.join(project.root, '.codex/config.toml')), toml);
});
