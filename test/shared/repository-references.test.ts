// Fails when a tracked file names the old `IbrahimHafez1/loadwise` repository or account outside the kept identifiers.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { test } from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';

interface AllowedReference {
  path: RegExp;
  // Omitted for a historic record whose every mention stays as written.
  occurrence?: RegExp;
  reason: string;
}

const oldAccount = /ibrahimhafez1/i;

const allowedReferences: AllowedReference[] = [
  {
    path: /^test\/shared\/repository-references\.test\.ts$/,
    reason: 'This guard names the old account to find it.',
  },
  {
    path: /^(CHANGELOG\.md|docs\/changelog\/0\.1-0\.12\.md)$/,
    reason: 'Historic release notes keep the links they were published with.',
  },
  {
    path: /^bench\/corpus\/reviews\/[^/]+\.md$/,
    reason: 'Historic corpus review records keep the links they were written with.',
  },
  {
    path: /^\.github\/CODEOWNERS$/,
    occurrence: /@IbrahimHafez1\b/g,
    reason: 'The default code owner is the maintainer user account, which still exists.',
  },
  {
    path: /^GOVERNANCE\.md$/,
    occurrence: /\[@IbrahimHafez1\]\(https:\/\/github\.com\/IbrahimHafez1\)/g,
    reason: "The lead maintainer row links the maintainer's user profile.",
  },
  {
    path: /^\.github\/FUNDING\.yml$/,
    occurrence: /github: IbrahimHafez1$/g,
    reason: 'GitHub Sponsors stays on the personal account.',
  },
  {
    path: /^(README\.md|docs\/index\.mdx|package\.json|package-lock\.json)$/,
    occurrence: /https:\/\/github\.com\/sponsors\/IbrahimHafez1\b/g,
    reason: 'GitHub Sponsors stays on the personal account.',
  },
  {
    path: /^(engine\/internal\/editorsetup\/(launcher|(audit|cases|setup)_test)\.go|test\/editor\/(doctor|setup)\.test\.ts)$/,
    occurrence: /ibrahimhafez1\\?\.loadwise/gi,
    reason:
      'Earlier releases installed the extension under this id; setup removes it and doctor reports it, so their tests name it.',
  },
  {
    path: /^(docs\/editor\.mdx|changes\/editor-publisher-id\.md)$/,
    occurrence: /`IbrahimHafez1\.loadwise`/g,
    reason: 'Tells users who installed the VSIX by hand which old extension to remove.',
  },
  {
    path: /^(\.github\/workflows\/sign-published-release\.yml|docs\/release-signatures\.md)$/,
    occurrence: /https:\/\/github\.com\/IbrahimHafez1\/loadwise\/blob\/main\/docs\/release-signatures\.md#v1/g,
    reason: 'The predicate type identifies the attestation format, not a location.',
  },
  {
    path: /^docs\/release-signatures\.md$/,
    occurrence: /`?(-R )?IbrahimHafez1\/loadwise`?/g,
    reason: 'Releases up to and including 0.10.0 were signed by the repository under its old name.',
  },
  {
    path: /^(docs\/github-action\.mdx|changes\/move-to-loadwise-dev\.md)$/,
    occurrence: /`(uses: )?IbrahimHafez1\/loadwise@v0`/g,
    reason: 'Tells users that workflows on the old Action name keep working through the redirect.',
  },
  {
    path: /^docs\/case-studies\/playwright-launch-server\.mdx$/,
    occurrence: /https:\/\/gist\.github\.com\/IbrahimHafez1\//g,
    reason: "The reproduction is a gist on the maintainer's user account.",
  },
  {
    path: /^\.github\/scripts\/ai-review-rotation\.test\.mjs$/,
    occurrence: /login: 'IbrahimHafez1'/g,
    reason: 'The fixture pull request author is the maintainer user account.',
  },
];

function trackedMatches(): { file: string; line: string }[] {
  const result = spawnSync('git', ['grep', '-z', '-n', '-I', '-i', '-e', oldAccount.source], {
    cwd: packageRoot,
    encoding: 'utf8',
    maxBuffer: 64 * 1024 * 1024,
  });
  assert.ok(result.status === 0 || result.status === 1, result.stderr || 'git grep failed');
  return result.stdout
    .split('\n')
    .filter(Boolean)
    .map((entry) => {
      const [file, , ...rest] = entry.split('\0');
      return { file, line: rest.join('\0') };
    });
}

function isAllowed(file: string, line: string): boolean {
  const entries = allowedReferences.filter((entry) => entry.path.test(file));
  let remaining = line;
  for (const entry of entries) {
    if (!entry.occurrence) return true;
    remaining = remaining.replace(entry.occurrence, '');
  }
  return !oldAccount.test(remaining);
}

test('tracked files name the old repository or account only where an allowlist entry explains why', () => {
  const matches = trackedMatches();
  assert.ok(matches.length > 0, 'expected the allowlisted references to be found');
  const unexpected = matches
    .filter(({ file, line }) => !isAllowed(file, line))
    .map(({ file, line }) => `${file}: ${line.trim()}`);
  assert.deepEqual(
    unexpected,
    [],
    'Replace IbrahimHafez1/loadwise with loadwise-dev/loadwise, or add an allowlist entry with a reason.',
  );
});

test('every allowlist entry still matches a tracked file', () => {
  const matches = trackedMatches();
  const unused = allowedReferences
    .filter(
      (entry) =>
        !matches.some(({ file, line }) => entry.path.test(file) && (!entry.occurrence || line.match(entry.occurrence))),
    )
    .map((entry) => entry.reason);
  assert.deepEqual(unused, []);
});
