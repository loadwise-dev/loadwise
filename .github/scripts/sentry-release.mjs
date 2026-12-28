import { execFileSync } from 'node:child_process';
import { appendFileSync, readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
import { requireProgram } from './find-program.mjs';

export function identifyRelease({
  manifest,
  published,
  tag,
  head,
  tags,
  ancestors,
  verifiedCommit,
  verifiedIntegrity,
}) {
  const { name, version } = manifest;
  if (name !== 'loadwise' || tag !== `v${version}` || tags.get(tag) !== head)
    throw new Error('The checked-out version, tag and commit must match.');
  const npmVersion = published.versions?.[version];
  const workflowVerified = Boolean(verifiedCommit || verifiedIntegrity);
  const proofMismatch =
    workflowVerified &&
    (verifiedCommit !== head || !verifiedIntegrity || npmVersion?.dist?.integrity !== verifiedIntegrity);
  if (
    published.name !== name ||
    !npmVersion ||
    proofMismatch ||
    (npmVersion.gitHead ? npmVersion.gitHead !== head : !workflowVerified)
  )
    throw new Error('The public npm version does not identify this release commit.');

  // A delayed approval or a backport may follow a newer release on another branch.
  // Stay on this build's first-parent release line, ignoring unpublished and moving tags.
  const released = new Set();
  for (const [priorVersion, metadata] of Object.entries(published.versions)) {
    if (metadata.gitHead && tags.get('v' + priorVersion) === metadata.gitHead) released.add(metadata.gitHead);
  }
  const previous = ancestors.find((commit) => commit !== head && released.has(commit));
  return { release: name + '@' + version, commit: head, previous };
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const git = (...args) => execFileSync(requireProgram('git'), args, { encoding: 'utf8' }).trim();
  const response = await fetch('https://registry.npmjs.org/loadwise', { signal: AbortSignal.timeout(30000) });
  if (!response.ok) throw new Error(`npm registry returned HTTP ${response.status}.`);
  const tags = new Map(
    git('for-each-ref', '--format=%(refname:strip=2) %(objectname) %(*objectname)', 'refs/tags')
      .split('\n')
      .map((row) => {
        const [tag, object, peeled] = row.trim().split(' ');
        return [tag, peeled || object];
      }),
  );
  const manifest = JSON.parse(readFileSync('package.json', 'utf8'));
  const { release, commit, previous } = identifyRelease({
    manifest,
    published: await response.json(),
    tag: process.env.RELEASE_TAG,
    head: git('rev-parse', 'HEAD'),
    tags,
    ancestors: git('rev-list', '--first-parent', 'HEAD').split('\n'),
    verifiedCommit: process.env.VERIFIED_COMMIT,
    verifiedIntegrity: process.env.VERIFIED_PACKAGE_INTEGRITY,
  });
  if (!previous)
    console.log('No earlier published tag in this commit history. Creating the release without a commit range.');
  const maps = Boolean(manifest.scripts?.['build:sentry']);
  if (!maps) console.log('This published version predates the Loadwise source-map build. Skipping symbol upload.');
  appendFileSync(
    process.env.GITHUB_OUTPUT,
    `release=${release}\ncommit=${commit}\nprevious=${previous ?? ''}\nmaps=${maps}\n`,
  );
}
