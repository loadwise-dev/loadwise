import { execFile } from 'node:child_process';
import { access, mkdir, mkdtemp, rm, stat } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import semver from 'semver';
import { packageManifest, packageRoot } from '../shared/package-root.js';
import { renameWithRetry } from '../shared/system/atomic-write.js';
import { fileKey } from '../shared/system/file-key.js';

const execute = promisify(execFile);
const installTimeoutMs = 300_000;

export function editorDataDirectory(): string {
  const home = os.homedir();
  if (process.platform === 'win32')
    return path.join(
      absoluteSetting(process.env.LOCALAPPDATA) ?? path.join(home, 'AppData', 'Local'),
      'loadwise',
      'editor',
    );
  if (process.platform === 'darwin') return path.join(home, 'Library', 'Application Support', 'loadwise', 'editor');
  return path.join(
    absoluteSetting(process.env.XDG_DATA_HOME) ?? path.join(home, '.local', 'share'),
    'loadwise',
    'editor',
  );
}

export function absoluteSetting(value: string | undefined): string | undefined {
  return value && path.isAbsolute(value) ? value : undefined;
}

async function npmCommand(): Promise<string[]> {
  const currentNpm = absoluteSetting(process.env.npm_execpath);
  if (currentNpm && path.basename(currentNpm) === 'npm-cli.js' && (await isFile(currentNpm)))
    return [process.execPath, currentNpm];
  if (process.platform !== 'win32') return ['npm'];
  // Launch the npm JavaScript entry directly so paths never need cmd.exe quoting.
  const directories = [
    path.dirname(process.execPath),
    ...(process.env.PATH || '').split(path.delimiter).filter(path.isAbsolute),
  ];
  const candidates = directories.map((directory) => path.join(directory, 'node_modules', 'npm', 'bin', 'npm-cli.js'));
  for (const candidate of candidates) {
    if (await isFile(candidate)) return [process.execPath, candidate];
  }
  throw new Error(
    'Loadwise editor setup needs npm to prepare the language server. Install npm alongside Node.js and rerun setup.',
  );
}

async function isFile(filename: string): Promise<boolean> {
  return stat(filename).then(
    (entry) => entry.isFile(),
    () => false,
  );
}

export interface EditorServerCommand {
  command: string;
  args: [string, 'lsp', '--stdio'];
}

const serverCli = path.join('node_modules', 'loadwise', 'dist', 'bin', 'loadwise.js');

function editorServerDestination(): string {
  return path.join(
    editorDataDirectory(),
    'servers',
    [packageManifest.version, process.platform, process.arch].join('-'),
  );
}

/** The CLI of this version's per-user install, which `ensureEditorServer` prepares. */
export function editorServerCli(): string {
  return path.join(editorServerDestination(), serverCli);
}

/** A generated task can still use a previous install for this user and platform. */
export function editorServerVersion(cli: string): string | null {
  if (!path.isAbsolute(cli)) return null;
  const servers = path.dirname(editorServerDestination());
  const [install] = path.relative(servers, cli).split(path.sep);
  const suffix = `-${process.platform}-${process.arch}`;
  const platformFolder = process.platform === 'win32' ? install.toLowerCase() : install;
  if (!platformFolder.endsWith(suffix) || fileKey(cli) !== fileKey(path.join(servers, install, serverCli))) return null;
  return semver.valid(install.slice(0, -suffix.length));
}

export async function ensureEditorServer(): Promise<EditorServerCommand> {
  const destination = editorServerDestination();
  const versions = path.dirname(destination);
  const cli = serverCli;
  const command: EditorServerCommand = {
    command: process.execPath,
    args: [editorServerCli(), 'lsp', '--stdio'],
  };
  if (await isFile(command.args[0])) return command;
  await mkdir(versions, { recursive: true });
  const stage = await mkdtemp(path.join(versions, '.install-'));
  try {
    const [executable, ...prefix] = await npmCommand();
    // install-links packs the running distribution, including an unreleased checkout or npx install,
    // into the destination instead of linking back to an evictable package cache.
    await execute(
      executable,
      [
        ...prefix,
        'install',
        '--prefix',
        stage,
        '--install-links',
        '--global=false',
        '--prefer-offline',
        '--omit=dev',
        '--include=optional',
        '--ignore-scripts',
        '--no-bin-links',
        '--no-audit',
        '--no-fund',
        '--no-save',
        packageRoot,
      ],
      // A stalled npm can trap SIGTERM and leave setup waiting instead of falling back to the running CLI.
      { cwd: stage, windowsHide: true, timeout: installTimeoutMs, killSignal: 'SIGKILL' },
    );
    await access(path.join(stage, cli));
    try {
      renameWithRetry(stage, destination);
    } catch (error) {
      // Concurrent setups may finish the same immutable version while this one is preparing it.
      if (!(await isFile(command.args[0]))) throw error;
    }
    return command;
  } finally {
    await rm(stage, { recursive: true, force: true });
  }
}
