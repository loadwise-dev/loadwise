import fs from 'node:fs';
import path from 'node:path';
import { listFiles } from '../../shared/system/project-files.js';

const maxExerciseFiles = 5000;
const variantPattern = /^([\w-]+)_([1-9]\d{0,2})(_correct)?\.[cm]?[jt]sx?$/;

function manifestFor(file: string) {
  const match = variantPattern.exec(path.posix.basename(file));
  if (!match) return;
  const directory = path.posix.dirname(file);
  return { directory, manifest: path.posix.join(directory, match[1] + '.info.yml'), id: Number(match[2]) };
}

function mayContainExercises(inventory: readonly string[]): boolean {
  if (inventory.length > maxExerciseFiles || !inventory.some((file) => file.endsWith('.info.yml'))) return false;
  const known = new Set(inventory);
  return inventory.some((file) => {
    const variant = manifestFor(file);
    return variant !== undefined && known.has(variant.manifest);
  });
}

function stamp(file: string): string | undefined {
  const stat = fs.lstatSync(file, { bigint: true, throwIfNoEntry: false });
  if (stat?.isFile()) return [stat.dev, stat.ino, stat.size, stat.mtimeNs, stat.ctimeNs].join(':');
}

function stillMatchesInventory(root: string, inventory: readonly string[]): boolean {
  const coverage = { skippedLink: false, skippedFiles: [] };
  const current = listFiles(root, [], undefined, undefined, coverage);
  return (
    !coverage.skippedLink &&
    !coverage.skippedFiles.length &&
    current.length === inventory.length &&
    current.every((file, index) => file === inventory[index])
  );
}

function exerciseSnapshot(
  root: string,
  inventory: readonly string[],
  completeScope: boolean,
): (() => boolean) | undefined {
  if (!completeScope || !mayContainExercises(inventory)) return;
  try {
    const canonical = fs.realpathSync.native(root);
    const files = inventory.map((file) => path.join(canonical, file));
    const stamps = files.map(stamp);
    if (stamps.includes(undefined)) return;
    // A best-effort stability check for this optional proof, not a filesystem transaction.
    return () => {
      try {
        return (
          fs.realpathSync.native(root) === canonical &&
          stillMatchesInventory(root, inventory) &&
          files.every((file, index) => stamp(file) === stamps[index])
        );
      } catch {
        return false;
      }
    };
  } catch {
    // An incomplete capture cannot justify hiding a default finding.
  }
}

export { exerciseSnapshot, manifestFor, variantPattern };
