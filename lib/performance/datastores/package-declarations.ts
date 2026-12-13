import type { Node } from 'typescript';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

// The pg driver and the typings that declare its classes.
export const PG_PACKAGES: readonly string[] = ['pg', '@types/pg', 'pg-pool', '@types/pg-pool'];

const nodeModulesMarker = '/node_modules/';

// The package folder (`.../node_modules/ioredis`) a declaration's file sits in, when that package
// is one of `packages`. The last `node_modules` segment names the package, so a nested copy counts.
export function declaringPackageFolder(declaration: Node, packages: readonly string[]): string | undefined {
  const filename = normalizeSlashes(declaration.getSourceFile().fileName);
  const start = filename.lastIndexOf(nodeModulesMarker);
  if (start < 0) return;
  const packageStart = start + nodeModulesMarker.length;
  const name = packages.find((candidate) => filename.startsWith(candidate + '/', packageStart));
  return name === undefined ? undefined : filename.slice(0, packageStart) + name;
}
