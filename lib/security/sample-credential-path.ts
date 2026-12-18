// Where a credential sits decides whether its format alone confirms it: a token or key under an example, demo,
// sample, test or fixture path is usually a documented or revoked value, so it is reported but not confirmed. Both
// secret scanners judge the same path, taken from the repository root, so a project kept in a folder named like a
// demo is judged by the paths inside it only when it is its own repository.
import fs from 'node:fs';
import path from 'node:path';

// A whole name segment between ".", "-" or "_" separators, so "resample.ts" and "sampleService.ts" do not count but
// "user.example.ts", "docker-examples" and "__tests__" do.
const sampleWord = /^(?:examples?|samples?|demos?|fixtures?|tests?|specs?|mocks?)$/i;
const nameSeparators = /[._-]+/;

/** Repository roots already found, by folder; each scan keeps its own, so a later `git init` is seen. */
type RepositoryRootCache = Map<string, string | undefined>;

function hasSampleSegment(name: string): boolean {
  return name.split(nameSeparators).some((segment) => sampleWord.test(segment));
}

/** True for a repository-relative path under an example, demo, sample, test or fixture folder, or named like one. */
function isSampleCredentialPath(relativePath: string): boolean {
  return relativePath.split(/[\\/]/).some(hasSampleSegment);
}

/** The nearest folder at or above `folder` that holds `.git`, or undefined outside a repository. */
function repositoryRoot(folder: string, cache: RepositoryRootCache = new Map()): string | undefined {
  if (cache.has(folder)) return cache.get(folder);
  const parent = path.dirname(folder);
  let root: string | undefined;
  if (fs.existsSync(path.join(folder, '.git'))) root = folder;
  else if (parent !== folder) root = repositoryRoot(parent, cache);
  cache.set(folder, root);
  return root;
}

/**
 * The file's path from its repository root, or from the scan root outside a repository. A file outside both
 * keeps only its name.
 */
function repositoryRelativePath(
  absoluteFile: string,
  scanRoot = process.cwd(),
  cache: RepositoryRootCache = new Map(),
): string {
  const file = path.resolve(absoluteFile);
  const root = repositoryRoot(path.dirname(file), cache) ?? path.resolve(scanRoot);
  const relative = path.relative(root, file);
  if (!relative || relative.startsWith('..') || path.isAbsolute(relative)) return path.basename(file);
  return relative.split(path.sep).join('/');
}

export { isSampleCredentialPath, repositoryRelativePath, repositoryRoot };
export type { RepositoryRootCache };
