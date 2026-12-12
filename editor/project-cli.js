import { readFile, realpath, stat } from 'node:fs/promises';
import path from 'node:path';
import semver from 'semver';

// Prefer the project's checkers when they speak the report format used by this server.
const compatibleVersions = '^0.6.0 || ^0.7.0 || ^0.8.0 || 0.9.0-rc.1 || ^0.9.0 || ^0.10.0 || ^0.11.0';

async function checkerIn(directory, manifest) {
  const cli = manifest?.bin?.loadwise;
  if (
    manifest?.name !== 'loadwise' ||
    typeof cli !== 'string' ||
    !semver.satisfies(manifest.version, compatibleVersions)
  )
    return;
  if (manifest.engines?.node && !semver.satisfies(process.versions.node, manifest.engines.node)) return;
  if (path.isAbsolute(cli)) return;
  const packageRoot = await realpath(directory);
  const script = await realpath(path.resolve(packageRoot, cli));
  const relative = path.relative(packageRoot, script);
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) return;
  if ((await stat(script)).isFile()) return script;
}

async function enclosingRepository(folder) {
  for (let directory = folder; ; directory = path.dirname(directory)) {
    try {
      const marker = await stat(path.join(directory, '.git'));
      return marker.isDirectory() || marker.isFile() ? directory : folder;
    } catch (error) {
      if (error.code !== 'ENOENT') return folder;
    }
    if (path.dirname(directory) === directory) return;
  }
}

async function workspaceMember(root, folder) {
  const { isWorkspaceMember } = await import('./server/dist/lib/shared/workspaces.js');
  return isWorkspaceMember(root, folder);
}

export async function projectCli(folder, isMember = workspaceMember) {
  const project = await realpath(folder).catch(() => undefined);
  if (!project) return;
  const repository = await enclosingRepository(project);
  for (let root = project; ; root = path.dirname(root)) {
    const directory = path.join(root, 'node_modules', 'loadwise');
    let contents;
    try {
      contents = await readFile(path.join(directory, 'package.json'), 'utf8');
    } catch (error) {
      if (error.code !== 'ENOENT' || root === repository || path.dirname(root) === root) return;
      continue;
    }
    try {
      if (!repository && root !== project && !(await isMember(root, project))) {
        if (path.dirname(root) === root) return;
        continue;
      }
      return await checkerIn(directory, JSON.parse(contents));
    } catch {
      // An incomplete install should use the bundled checkers until the next configuration request.
      return;
    }
  }
}
