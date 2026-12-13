// Whether a path stays inside a workspace folder. Reads only need the lexical check; anything the
// server writes, or asks the editor to write, also resolves symbolic links, so a link inside the
// folder cannot send the write elsewhere.
import path from 'node:path';
import fs from 'node:fs';
import { fileURLToPath } from 'node:url';
import { readBoundedFixText } from '../shared/fix/read-fix-text.js';
import { fileKey } from '../shared/system/file-key.js';
import { isPathInside, isPathInsideOrEqual } from '../shared/system/path-inside.js';
import { realTarget } from '../shared/system/real-target.js';

/**
 * `isRealPathInside` for many files of one folder at one moment: the folder and each file are
 * resolved once, which matters when a report carries thousands of fixes.
 */
function realPathChecker(root: string): (filename: string) => boolean {
  let realRoot: string | undefined;
  const checked = new Map<string, boolean>();
  function check(filename: string): boolean {
    if (!isPathInsideOrEqual(root, filename)) return false;
    try {
      realRoot ??= realTarget(root);
      return isPathInsideOrEqual(realRoot, realTarget(filename));
    } catch {
      // A link loop or an unreadable folder: the target cannot be shown to stay inside.
      return false;
    }
  }
  return (filename) => {
    let inside = checked.get(filename);
    if (inside === undefined) {
      inside = check(filename);
      checked.set(filename, inside);
    }
    return inside;
  };
}

/** Whether `filename`, with every link on its path resolved, is inside the real folder `root`. */
function isRealPathInside(root: string, filename: string): boolean {
  return realPathChecker(root)(filename);
}

function hasSeparatelyListedComponent(left: string, right: string): boolean {
  let leftPart = left;
  let rightPart = right;
  while (true) {
    const leftParent = path.dirname(leftPart);
    const rightParent = path.dirname(rightPart);
    const leftName = path.basename(leftPart);
    const rightName = path.basename(rightPart);
    if (leftName !== rightName) {
      const leftListed = fs.readdirSync(leftParent);
      const rightListed = leftParent === rightParent ? leftListed : fs.readdirSync(rightParent);
      if (leftListed.includes(leftName) && rightListed.includes(rightName)) return true;
    }
    if (leftParent === leftPart || rightParent === rightPart) return false;
    leftPart = leftParent;
    rightPart = rightParent;
  }
}

/** Compare alternate case spellings only when both names refer to the same native file. */
function samePathSpelling(left: string, right: string): boolean {
  if (left === right) return true;
  if (left.toLowerCase() !== right.toLowerCase()) return false;
  try {
    // A component spelled two ways and listed under each spelling is a separate entry (an alias
    // symlink or a distinct folder), not one folded name, wherever it sits in the path.
    if (hasSeparatelyListedComponent(left, right)) return false;
    const first = fs.statSync(left, { bigint: true });
    const second = fs.statSync(right, { bigint: true });
    return first.ino !== 0n && first.ino === second.ino && first.dev === second.dev;
  } catch {
    return false;
  }
}

/** Resolve `file` inside `rootPath`, returning `undefined` if it escapes (or equals `rootPath` unless `allowRoot`). */
function insideRoot(rootPath: string, file: string, allowRoot = false): string | undefined {
  const filename = path.resolve(rootPath, file);
  const contained = allowRoot ? isPathInsideOrEqual(rootPath, filename) : isPathInside(rootPath, filename);
  return contained ? filename : undefined;
}

/** Read open editor text or bounded disk text for source-snapshot verification. */
function readEditorSnapshotText(
  openText: string | undefined,
  filename: string,
  maximumBytes: number,
): string | undefined {
  if (openText !== undefined) return openText.length <= maximumBytes ? openText : undefined;
  return readBoundedFixText(filename, maximumBytes);
}

function filenameOf(uri: string): string | undefined {
  if (!uri.startsWith('file:')) return;
  try {
    return fileURLToPath(uri);
  } catch {
    return undefined;
  }
}

export { fileKey, filenameOf, insideRoot, isRealPathInside, readEditorSnapshotText, realPathChecker, samePathSpelling };
