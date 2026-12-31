import fs from 'node:fs';
import path from 'node:path';

function realDirectory(directory: string): string {
  try {
    return fs.realpathSync.native(directory);
  } catch {
    return path.resolve(directory);
  }
}

export { realDirectory };
