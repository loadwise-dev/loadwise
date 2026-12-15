// Lexical path containment. `path.relative` resolves both paths first, so trailing separators and `.`
// segments do not matter, Windows drive letters compare case-insensitively, a sibling such as `/a/bc`
// comes out as `../bc` rather than matching the `/a/b` prefix, and a path on another Windows drive comes
// out absolute. None of this follows symbolic links; callers that need that pass real paths.
import path from 'node:path';

type PathFlavor = Pick<typeof path, 'relative' | 'isAbsolute' | 'sep'>;

function relativeInside(parent: string, child: string, pathFlavor: PathFlavor = path): string | undefined {
  const relative = pathFlavor.relative(parent, child);
  const escapes = relative === '..' || relative.startsWith('..' + pathFlavor.sep) || pathFlavor.isAbsolute(relative);
  return escapes ? undefined : relative;
}

/** Whether `child` lies strictly below `parent`; the same path is not inside itself. */
function isPathInside(parent: string, child: string, pathFlavor: PathFlavor = path): boolean {
  return Boolean(relativeInside(parent, child, pathFlavor));
}

/** Whether `child` is `parent` itself or lies below it. */
function isPathInsideOrEqual(parent: string, child: string, pathFlavor: PathFlavor = path): boolean {
  return relativeInside(parent, child, pathFlavor) !== undefined;
}

export { isPathInside, isPathInsideOrEqual, relativeInside };
