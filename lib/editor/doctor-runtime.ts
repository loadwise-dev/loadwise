import fs from 'node:fs';
import path from 'node:path';
import semver from 'semver';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { packageManifest } from '../shared/package-root.js';
import { fileKey } from '../shared/system/file-key.js';
import { isRecord } from '../shared/system/is-record.js';
import { absoluteSetting, editorServerCli } from './setup-server.js';

export function accessibleFile(file: string, executable = false): boolean {
  try {
    const stat = fs.statSync(file, { throwIfNoEntry: false });
    if (!stat?.isFile() || (!executable && stat.size === 0)) return false;
    fs.accessSync(file, executable && process.platform !== 'win32' ? fs.constants.X_OK : fs.constants.R_OK);
    return true;
  } catch {
    // A denied PATH entry must not hide a later working installation.
    return false;
  }
}

const maxManifestBytes = 1024 * 1024;

function nodeStatus(directories: string[]) {
  const required = packageManifest.engines.node;
  const binary = process.platform === 'win32' ? 'node.exe' : 'node';
  const candidate = directories
    .map((directory) => path.join(directory, binary))
    .find((file) => accessibleFile(file, true));
  if (!candidate) {
    return {
      status: 'missing',
      reason: 'Workspace tasks need node on PATH. Add the Node.js bin directory to PATH and restart the editor.',
    };
  }
  // A different PATH entry may be a project-supplied command. Never launch it to probe its version.
  try {
    if (fs.statSync(candidate).size === 0)
      return { status: 'invalid', reason: 'The first node on PATH is empty. Repair the Node.js installation.' };
    if (fileKey(fs.realpathSync.native(candidate)) === fileKey(fs.realpathSync.native(process.execPath))) {
      return semver.satisfies(process.versions.node, required)
        ? { status: 'available', version: process.versions.node }
        : {
            status: 'incompatible',
            version: process.versions.node,
            reason: `Install Node.js ${required} and restart the editor.`,
          };
    }
  } catch {
    // A disappearing launcher cannot be verified either.
  }
  return {
    status: 'unverified',
    reason: `Check the first node on PATH in your editor. Tasks require Node.js ${required}.`,
  };
}

// Match setup's npm search without running a command from the workspace.
function hasNpm(directories: string[]): boolean {
  const current = absoluteSetting(process.env.npm_execpath);
  if (current && path.basename(current) === 'npm-cli.js' && accessibleFile(current)) return true;
  if (process.platform !== 'win32')
    return directories.some((directory) => accessibleFile(path.join(directory, 'npm'), true));
  return [path.dirname(process.execPath), ...directories].some((directory) =>
    accessibleFile(path.join(directory, 'node_modules', 'npm', 'bin', 'npm-cli.js')),
  );
}

function serverVersion(manifest: string): string | null {
  try {
    if (!accessibleFile(manifest)) return null;
    const source = readBoundedFixText(manifest, maxManifestBytes);
    if (!source) return null;
    const metadata: unknown = JSON.parse(source);
    if (!isRecord(metadata) || metadata.name !== packageManifest.name || typeof metadata.version !== 'string')
      return null;
    return semver.valid(metadata.version);
  } catch {
    // Do not include parser messages or machine paths in the diagnostic.
    return null;
  }
}

function serverStatus() {
  const cli = editorServerCli();
  const distribution = path.dirname(path.dirname(cli));
  const installation = path.resolve(distribution, '../../..');
  if (!fs.existsSync(installation)) {
    return {
      status: 'missing',
      reason:
        'For a separate language server, run loadwise editor setup --editor <name>. The VSIX bundles its own server.',
    };
  }
  const version = serverVersion(path.join(path.dirname(distribution), 'package.json'));
  const repair =
    'Move the affected per-user server installation aside, then rerun loadwise editor setup for your editor.';
  if (
    !version ||
    !accessibleFile(cli) ||
    !accessibleFile(path.join(distribution, 'lib', 'editor', 'language-server.js'))
  ) {
    return { status: 'incomplete', reason: `Server files are missing or unreadable. ${repair}` };
  }
  if (!semver.eq(version, packageManifest.version)) {
    return { status: 'mismatch', version, reason: `The per-user server version differs from the CLI. ${repair}` };
  }
  return { status: 'available', version };
}

export function doctorRuntime(directory = process.cwd()) {
  const entries = process.env.PATH?.split(path.delimiter) ?? [];
  // The watch task starts in the workspace. npm runs in a fresh staging directory, so only
  // absolute PATH entries can reliably identify its installation before setup.
  const taskPaths = entries
    .filter((entry) => entry || process.platform !== 'win32')
    .map((entry) => path.resolve(directory, entry));
  const npmPaths = entries.filter(path.isAbsolute);
  return {
    nodePath: nodeStatus(taskPaths),
    npm: hasNpm(npmPaths)
      ? { status: 'available' }
      : { status: 'missing', reason: 'Install npm alongside Node.js and add its absolute bin directory to PATH.' },
    server: serverStatus(),
  };
}
