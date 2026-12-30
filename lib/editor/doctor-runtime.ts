import fs from 'node:fs';
import path from 'node:path';
import semver from 'semver';
import { packageManifest } from '../shared/package-root.js';
import { fileKey } from '../shared/system/file-key.js';
import { absoluteSetting, accessibleFile, editorServerStatus } from './setup-server.js';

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
    server: editorServerStatus(),
  };
}
