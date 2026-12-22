// The folder that owns a source file, decided from the folders alone.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { realDirectory } from './project-root.js';

// Rules ask for the project of every source file, so the answers are shared for the length of one
// scan. Each folder maps to the nearest package.json folder at or above it, to the Git work-tree root
// when the walk ends there, or to undefined when the walk ends at the temp or home folder.
const projectRootByDirectory = new Map<string, string | undefined>();
let temporaryDirectory: string | undefined;
let homeDirectory: string | undefined;

function resetProjectRootCache(): void {
  projectRootByDirectory.clear();
  temporaryDirectory = undefined;
  homeDirectory = undefined;
}

// The real path, because Windows can report the temp folder by its 8.3 short name
// (C:\Users\ABCDEF~1\...).
function realTemporaryDirectory(): string {
  temporaryDirectory ??= realDirectory(os.tmpdir());
  return temporaryDirectory;
}

function realHomeDirectory(): string {
  homeDirectory ??= realDirectory(os.homedir());
  return homeDirectory;
}

function isGitWorkTreeRoot(directory: string): boolean {
  return fs.existsSync(path.join(directory, '.git'));
}

function nearestProjectRoot(directory: string): string | undefined {
  const visited: string[] = [];
  let root: string | undefined;
  for (let candidate = directory; ; candidate = path.dirname(candidate)) {
    if (projectRootByDirectory.has(candidate)) {
      root = projectRootByDirectory.get(candidate);
      break;
    }
    visited.push(candidate);
    const realCandidate = realDirectory(candidate);
    // A package.json in the home folder (left by a stray `npm install` there) is not a project: taking
    // it would make every project on the disk without its own package.json part of one scan.
    if (realCandidate === realHomeDirectory()) break;
    if (fs.existsSync(path.join(candidate, 'package.json'))) {
      root = candidate;
      break;
    }
    // The repository is the project's outer boundary: a package.json above it belongs to other code.
    if (isGitWorkTreeRoot(candidate)) {
      root = candidate;
      break;
    }
    // A package.json above the temp folder must not make every sibling temp project part of this one.
    if (realCandidate === realTemporaryDirectory() || path.dirname(candidate) === candidate) break;
  }
  for (const candidate of visited) projectRootByDirectory.set(candidate, root);
  return root;
}

// The nearest package.json inside the Git repository marks the project whose schema files and drivers
// belong to the scanned code.
function findProjectRoot(start: string): string {
  let directory = path.resolve(start);
  if (fs.statSync(directory, { throwIfNoEntry: false })?.isFile()) directory = path.dirname(directory);
  return nearestProjectRoot(directory) ?? directory;
}

export { findProjectRoot, resetProjectRootCache };
