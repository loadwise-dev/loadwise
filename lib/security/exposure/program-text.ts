// "Does a project file mention X" scans shared by the rules that look for a library or a setting
// anywhere in the program. Each pattern reads every project source once per program.
import fs from 'node:fs';
import path from 'node:path';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../shared/types.js';

const dependencyPath = /[\\/]node_modules[\\/]/;
const matchesByProgram = new WeakMap<ProgramAdapter, Map<RegExp, readonly SourceFile[]>>();
const packageRootsByProgram = new WeakMap<ProgramAdapter, Map<string, string | undefined>>();

// The native program lists project sources itself; the TypeScript program lists every source.
function projectSources(program: ProgramAdapter): readonly SourceFile[] {
  const sources = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  return sources.filter((file) => !file.isDeclarationFile && !dependencyPath.test(file.fileName));
}

// The project sources whose text matches `pattern`, which must be neither global nor sticky.
function projectSourcesMatching(program: ProgramAdapter, pattern: RegExp): readonly SourceFile[] {
  let byPattern = matchesByProgram.get(program);
  if (!byPattern) {
    byPattern = new Map();
    matchesByProgram.set(program, byPattern);
  }
  let matching = byPattern.get(pattern);
  if (!matching) {
    matching = projectSources(program).filter((file) => pattern.test(file.text));
    byPattern.set(pattern, matching);
  }
  return matching;
}

function hasPackageManifest(directory: string): boolean {
  try {
    return fs.statSync(path.join(directory, 'package.json'), { throwIfNoEntry: false })?.isFile() === true;
  } catch {
    return false;
  }
}

function nearestPackageRoot(directory: string, roots: Map<string, string | undefined>): string | undefined {
  if (roots.has(directory)) return roots.get(directory);
  const parent = path.dirname(directory);
  const root = hasPackageManifest(directory)
    ? directory
    : parent === directory
      ? undefined
      : nearestPackageRoot(parent, roots);
  roots.set(directory, root);
  return root;
}

// The folder of the nearest package.json above a file, so a monorepo package is judged on its own
// sources. Undefined when no folder above has one.
function packageRootOf(program: ProgramAdapter, fileName: string): string | undefined {
  let roots = packageRootsByProgram.get(program);
  if (!roots) {
    roots = new Map();
    packageRootsByProgram.set(program, roots);
  }
  return nearestPackageRoot(path.dirname(path.resolve(fileName)), roots);
}

export { packageRootOf, projectSourcesMatching };
