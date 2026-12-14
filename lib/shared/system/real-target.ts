import fs from 'node:fs';
import path from 'node:path';

// Resolve links even when a proposed destination's parent directory does not exist yet (including
// dangling symlinks).
function realTarget(filename: string, depth = 0): string {
  if (depth > 40) throw new Error('Too many levels of symbolic links');
  try {
    return fs.realpathSync.native(filename);
  } catch (error) {
    const code = error instanceof Error && 'code' in error ? error.code : undefined;
    if (code !== 'ENOENT') throw error;
    // A trailing separator forces lstat to follow the final link instead of inspecting it.
    const root = path.parse(filename).root;
    while (filename.length > root.length && (filename.endsWith(path.sep) || filename.endsWith('/')))
      filename = filename.slice(0, -1);
    if (path.dirname(filename) === filename) throw error;
    const parent = realTarget(path.dirname(filename), depth);
    const link = fs.lstatSync(filename, { throwIfNoEntry: false });
    if (link?.isSymbolicLink()) {
      const target = path.resolve(parent, fs.readlinkSync(filename));
      return realTarget(target, depth + 1);
    }
    return path.join(parent, path.basename(filename));
  }
}

export { realTarget };
