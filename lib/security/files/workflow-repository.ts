// Facts about the repository a GitHub Actions file belongs to: whether GitHub runs the workflow at all, which
// action refs a `gh actions-lock` file pins to a commit, and who owns the repository on github.com. Each scan builds
// its own facts, so a lock file or remote changed between scans in one process is read again.
import fs from 'node:fs';
import path from 'node:path';
import { isMap, isScalar, parseDocument } from 'yaml';
import { repositoryRelativePath, repositoryRoot } from '../sample-credential-path.js';
import type { RepositoryRootCache } from '../sample-credential-path.js';

/** What the GitHub Actions checks know about the file's repository. */
interface WorkflowRepository {
  /** False for a workflow file outside the repository root's .github/workflows, which GitHub never runs. */
  runsWorkflows: boolean;
  /** `owner/action@ref` entries a `gh actions-lock` file maps to a commit. */
  lockedRefs: ReadonlySet<string>;
  /** The lower-case owner of the github.com `origin` remote, when known. */
  owner: string | undefined;
}

/** Repository facts for one scan. */
interface WorkflowRepositories {
  /** The file's path from its repository root, or from `scanRoot` outside a repository. */
  relativePath(absoluteFile: string, scanRoot?: string): string;
  workflow(absoluteFile: string): WorkflowRepository;
}

const rootWorkflowPath = /^\.github\/workflows\/[^/]+\.ya?ml$/i;
const workflowPath = /(?:^|\/)\.github\/workflows\/[^/]+\.ya?ml$/i;
const lockFile = path.join('.github', 'workflows', 'actions.lock');
// Git object ids are SHA-1 or SHA-256, written with their algorithm.
const lockedCommit = /^(?:sha1-[0-9a-f]{40}|sha256-[0-9a-f]{64})$/;
const lockedAction = /^[\w.-]+\/[\w./-]+@([^@\s]+)$/;
const originSection = /^\s*\[remote\s+"origin"\]\s*$/;
const sectionStart = /^\s*\[/;
const urlSetting = /^\s*url\s*=\s*(\S+)\s*$/;
const urlWithScheme = /^[a-z][\w+.-]*:\/\//i;
// The scp-like form Git accepts for SSH remotes: `[user@]host:owner/repository`.
const scpLikeRemote = /^(?:[^@/:]+@)?([^/:]+):\/*([^/\s]+)\//;
const githubHost = 'github.com';

function readText(file: string): string | undefined {
  try {
    return fs.readFileSync(file, 'utf8');
  } catch {
    return undefined;
  }
}

// An entry pins its action only when its `ref` repeats the ref in its key and its `commit` is a whole object id.
function lockedEntry(key: unknown, value: unknown): string | undefined {
  if (typeof key !== 'string' || !isMap(value)) return undefined;
  const ref = lockedAction.exec(key)?.[1];
  const commit = value.get('commit');
  if (!ref || value.get('ref') !== ref || typeof commit !== 'string' || !lockedCommit.test(commit)) return undefined;
  return key;
}

// The `dependencies` map of the lock file. A document with any parse error, including a repeated key, pins nothing.
function lockedRefsIn(text: string | undefined): ReadonlySet<string> {
  const refs = new Set<string>();
  if (text === undefined) return refs;
  const document = parseDocument(text);
  const dependencies = document.errors.length ? undefined : document.get('dependencies');
  if (!isMap(dependencies)) return refs;
  for (const { key, value } of dependencies.items) {
    const locked = lockedEntry(isScalar(key) ? key.value : undefined, value);
    if (locked) refs.add(locked);
  }
  return refs;
}

// The owner in a github.com remote URL; any other host, including one that merely ends in github.com, gives none.
function githubOwnerOf(url: string): string | undefined {
  if (urlWithScheme.test(url)) {
    let parsed: URL;
    try {
      parsed = new URL(url);
    } catch {
      return undefined;
    }
    const owner = parsed.pathname.split('/')[1];
    return parsed.hostname.toLowerCase() === githubHost && owner ? owner.toLowerCase() : undefined;
  }
  const scpLike = scpLikeRemote.exec(url);
  return scpLike?.[1].toLowerCase() === githubHost ? scpLike[2].toLowerCase() : undefined;
}

// The owner in the `origin` URL of .git/config, for a github.com remote only.
function originOwnerOf(root: string): string | undefined {
  let owner: string | undefined;
  let inOrigin = false;
  for (const line of (readText(path.join(root, '.git', 'config')) ?? '').split(/\r?\n/)) {
    if (sectionStart.test(line)) inOrigin = originSection.test(line);
    const url = inOrigin ? urlSetting.exec(line)?.[1] : undefined;
    if (url) owner = githubOwnerOf(url);
  }
  return owner;
}

/**
 * Repository facts for one scan. `lockFiles` maps each lock file the scan may read (an eligible project file) to
 * the path to read it from; any other lock file is ignored.
 */
function workflowRepositories(lockFiles: ReadonlyMap<string, string> = new Map()): WorkflowRepositories {
  const roots: RepositoryRootCache = new Map();
  const lockedRefsByRoot = new Map<string, ReadonlySet<string>>();
  const ownerByRoot = new Map<string, string | undefined>();
  function lockedRefs(root: string): ReadonlySet<string> {
    let refs = lockedRefsByRoot.get(root);
    if (refs) return refs;
    const readPath = lockFiles.get(path.join(root, lockFile));
    refs = lockedRefsIn(readPath === undefined ? undefined : readText(readPath));
    lockedRefsByRoot.set(root, refs);
    return refs;
  }
  function owner(root: string): string | undefined {
    if (!ownerByRoot.has(root)) ownerByRoot.set(root, originOwnerOf(root));
    return ownerByRoot.get(root);
  }
  return {
    relativePath: (absoluteFile, scanRoot) => repositoryRelativePath(absoluteFile, scanRoot, roots),
    workflow(absoluteFile) {
      const root = repositoryRoot(path.dirname(path.resolve(absoluteFile)), roots);
      // Without a repository root nothing shows which `.github/workflows` GitHub would read, so the file may run.
      if (!root) return { runsWorkflows: true, lockedRefs: new Set(), owner: undefined };
      const relative = repositoryRelativePath(absoluteFile, root, roots);
      return {
        runsWorkflows: !workflowPath.test(relative) || rootWorkflowPath.test(relative),
        lockedRefs: lockedRefs(root),
        owner: owner(root),
      };
    },
  };
}

export { workflowRepositories };
export type { WorkflowRepositories, WorkflowRepository };
