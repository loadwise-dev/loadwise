import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import {
  foldFragments,
  parseFragment,
  readFragments,
  releaseFromArguments,
  releaseLinks,
} from '../../scripts/changelog.js';
import type { TestContext } from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';
import { tempDirectory } from './temp-project.js';

const repoRoot = packageRoot;

const sampleChangelog = [
  '# Changelog',
  '',
  '## [Unreleased]',
  '',
  '### Added',
  '',
  '- First existing entry.',
  '',
  '### Fixed',
  '',
  '- Existing fix.',
  '',
  '### Added',
  '',
  '- Duplicate heading entry.',
  '',
  '## [1.0.0] - 2026-01-01',
  '',
  '### Added',
  '',
  '- Released entry.',
  '',
].join('\n');

function fragmentText(section: string, body: string): string {
  return `---\nsection: ${section}\n---\n\n${body}\n`;
}

test('release references use existing tags and preserve notes on repeated generation', () => {
  const original = sampleChangelog.replace('## [1.0.0]', '## [1.1.0]\n\n- Another release.\n\n## [1.0.0]');
  const tags = new Set(['v1.1.0', 'v1.0.0']);
  const generated = releaseLinks(original, tags);
  assert.match(generated, /\[Unreleased\]: .*\/compare\/v1\.1\.0\.\.\.main/);
  assert.match(generated, /\[1\.1\.0\]: .*\/compare\/v1\.0\.0\.\.\.v1\.1\.0/);
  assert.match(generated, /\[1\.0\.0\]: .*\/releases\/tag\/v1\.0\.0/);
  assert.match(generated, /<!-- loadwise:release-links:start -->\n\n\[Unreleased\]/);
  assert.match(generated, /\/releases\/tag\/v1\.0\.0\n\n<!-- loadwise:release-links:end -->/);
  const futureRelease = original.replace('## [Unreleased]', '## [Unreleased]\n\n## [1.2.0]');
  assert.doesNotMatch(releaseLinks(futureRelease, tags), /\[1\.2\.0\]:/);
  assert.ok(generated.includes('- Another release.'));
  const withHandwrittenTail = generated + '\nHandwritten footer.\n';
  assert.equal(releaseLinks(withHandwrittenTail, tags), withHandwrittenTail);
});

test('release references survive a checkout with only the latest tag', () => {
  const original = sampleChangelog.replace('## [1.0.0]', '## [1.2.0]\n\n## [1.1.0]\n\n## [1.0.0]');
  const generated = releaseLinks(original, new Set(['v1.2.0', 'v1.1.0', 'v1.0.0']));
  assert.match(generated, /\[1\.2\.0\]: .*\/compare\/v1\.1\.0\.\.\.v1\.2\.0/);
  assert.match(generated, /\[1\.1\.0\]: .*\/compare\/v1\.0\.0\.\.\.v1\.1\.0/);
  assert.match(generated, /\[1\.0\.0\]: .*\/releases\/tag\/v1\.0\.0/);
  assert.equal(releaseLinks(generated, new Set(['v1.2.0'])), generated);
});

test('a shallow checkout adds a new release above the previously linked history', () => {
  const previous = releaseLinks(sampleChangelog, new Set(['v1.0.0']));
  const next = previous.replace('## [1.0.0]', '## [1.1.0]\n\n## [1.0.0]');
  const shallowTags = new Set(['v1.1.0']);
  const generated = releaseLinks(next, shallowTags);
  assert.match(generated, /\[Unreleased\]: .*\/compare\/v1\.1\.0\.\.\.main/);
  assert.match(generated, /\[1\.1\.0\]: .*\/compare\/v1\.0\.0\.\.\.v1\.1\.0/);
  assert.match(generated, /\[1\.0\.0\]: .*\/releases\/tag\/v1\.0\.0/);
  assert.equal(releaseLinks(generated, shallowTags), generated);
});

function project(context: TestContext, fragments: Record<string, string>): string {
  const root = tempDirectory(context, 'loadwise-changelog-');
  fs.writeFileSync(path.join(root, 'CHANGELOG.md'), sampleChangelog);
  fs.mkdirSync(path.join(root, 'changes'));
  for (const [name, text] of Object.entries(fragments)) fs.writeFileSync(path.join(root, 'changes', name), text);
  return root;
}

test('every committed fragment parses', () => {
  const fragments = readFragments(path.join(repoRoot, 'changes'));
  for (const { name, fragment } of fragments) assert.ok(fragment.entries.startsWith('- '), name);
});

test('folds into an existing heading after its entries and deletes the fragment', (context) => {
  const root = project(context, { 'a-fix.md': fragmentText('Fixed', 'New fix.') });
  assert.deepEqual(foldFragments(root), ['a-fix.md']);
  const changelog = fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8');
  assert.ok(changelog.includes('- Existing fix.\n- New fix.\n\n### Added\n\n- Duplicate'));
  assert.deepEqual(fs.readdirSync(path.join(root, 'changes')), []);
});

test('unreleased fragments stay above both plain and generated release-link footers', (context) => {
  const link = '[Unreleased]: https://example.org/compare/v1.0.0...main';
  for (const footer of [
    link,
    `<!-- loadwise:release-links:start -->\n\n${link}\n\n<!-- loadwise:release-links:end -->`,
  ]) {
    const root = project(context, {
      'fix.md': fragmentText('Fixed', 'Additional fix.'),
      'security.md': fragmentText('Security', 'Security note.'),
    });
    const file = path.join(root, 'CHANGELOG.md');
    const original = '## [Unreleased]\n\n### Fixed\n\n- Existing fix.';
    fs.writeFileSync(file, `${original}\n\n${footer}\n`);
    foldFragments(root);
    assert.equal(
      fs.readFileSync(file, 'utf8'),
      `${original}\n- Additional fix.\n\n### Security\n\n- Security note.\n\n${footer}\n`,
    );
  }
});

test('uses the first matching heading and keeps several bullets', (context) => {
  const root = project(context, { 'two.md': fragmentText('Added', '- One.\n- Two.') });
  foldFragments(root);
  const changelog = fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8');
  assert.ok(changelog.includes('- First existing entry.\n- One.\n- Two.\n\n### Fixed'));
});

test('creates a missing heading in Keep a Changelog order', (context) => {
  const root = project(context, {
    'changed.md': fragmentText('Changed', 'Changed thing.'),
    'security.md': fragmentText('Security', 'Security thing.'),
  });
  foldFragments(root);
  const changelog = fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8');
  assert.ok(changelog.includes('- First existing entry.\n\n### Changed\n\n- Changed thing.\n\n### Fixed'));
  assert.ok(changelog.includes('- Duplicate heading entry.\n\n### Security\n\n- Security thing.\n\n## [1.0.0]'));
});

test('section names allow horizontal padding without accepting an invalid first section', () => {
  const padded = fragmentText('\tAdded' + ' '.repeat(40_000), 'Entry.');
  assert.equal(parseFragment('padded.md', padded).section, 'Added');
  assert.throws(() => parseFragment('bad.md', fragmentText('Bad\nsection: Fixed', 'Entry.')), /unknown section "Bad"/);
});

test('rejects an unknown section and an empty body without touching the changelog', (context) => {
  assert.throws(() => parseFragment('bad.md', fragmentText('Improved', 'Text.')), /unknown section "Improved"/);
  assert.throws(() => parseFragment('empty.md', fragmentText('Added', '')), /entry text is empty/);
  const root = project(context, { 'bad.md': fragmentText('Improved', 'Text.'), 'ok.md': fragmentText('Added', 'Ok.') });
  assert.throws(() => foldFragments(root), /bad\.md/);
  assert.equal(fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8'), sampleChangelog);
  assert.deepEqual(fs.readdirSync(path.join(root, 'changes')).sort(), ['bad.md', 'ok.md']);
});

test('a release version starts its heading and links it ahead of the tag', (context) => {
  const root = project(context, { 'fix.md': fragmentText('Fixed', 'Release fix.') });
  const git = (...args: string[]) =>
    assert.equal(spawnSync('git', args, { cwd: root, windowsHide: true }).status, 0, `git ${args.join(' ')}`);
  git('init', '-q');
  git(
    '-c',
    'user.name=Test',
    '-c',
    'user.email=test@example.com',
    '-c',
    'commit.gpgsign=false',
    'commit',
    '-q',
    '--allow-empty',
    '-m',
    'base',
  );
  git('-c', 'tag.gpgsign=false', 'tag', 'v1.0.0');
  const release = { version: '1.1.0', date: '2026-12-04' };
  foldFragments(root, release);
  const changelogPath = path.join(root, 'CHANGELOG.md');
  const changelog = fs.readFileSync(changelogPath, 'utf8');
  assert.ok(changelog.includes('## [Unreleased]\n\n## [1.1.0] - 2026-12-04\n\n### Added\n\n- First existing entry.'));
  assert.ok(changelog.includes('- Existing fix.\n- Release fix.\n'));
  assert.match(changelog, /\[Unreleased\]: .*\/compare\/v1\.1\.0\.\.\.main/);
  assert.match(changelog, /\[1\.1\.0\]: .*\/compare\/v1\.0\.0\.\.\.v1\.1\.0/);
  assert.match(changelog, /\[1\.0\.0\]: .*\/releases\/tag\/v1\.0\.0/);
  foldFragments(root, release);
  assert.equal(fs.readFileSync(changelogPath, 'utf8'), changelog, 'a second run changes nothing');
});

test('the release version argument must be a version that package.json already has', () => {
  assert.equal(releaseFromArguments([]), undefined);
  assert.throws(() => releaseFromArguments(['v1.2.3']), /not a release version/);
  assert.throws(() => releaseFromArguments(['999.0.0']), /bump it to 999\.0\.0 first/);
});

test('ignores the README in the changes directory', (context) => {
  const root = project(context, { 'README.md': '# not a fragment' });
  assert.deepEqual(foldFragments(root), []);
});

test('accepts a changelog with CRLF line endings', (context) => {
  const root = project(context, { 'crlf.md': fragmentText('Fixed', 'Crlf fix.') });
  const changelogPath = path.join(root, 'CHANGELOG.md');
  fs.writeFileSync(changelogPath, sampleChangelog.replaceAll('\n', '\r\n'));
  foldFragments(root);
  assert.ok(fs.readFileSync(changelogPath, 'utf8').includes('- Existing fix.\n- Crlf fix.\n'));
});

test('folds multiline CRLF fragments with consistent LF line endings in existing and new sections', (context) => {
  const crlfFragment = ['---\r\nsection: Fixed\r\n---\r\n\r\n- First bullet.\r\n- Second bullet.\r\n'].join('');
  const newSectionFragment = [
    '---\r\nsection: Security\r\n---\r\n\r\n- First security note.\r\n- Second security note.\r\n',
  ].join('');
  const root = project(context, {
    '01-fixed.md': crlfFragment,
    '02-security.md': newSectionFragment,
  });
  foldFragments(root);
  const actual = fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8');
  assert.equal(actual.includes('\r'), false, 'folded changelog should not contain stray CR characters');
  const expected = sampleChangelog
    .replace('- Existing fix.\n', '- Existing fix.\n- First bullet.\n- Second bullet.\n')
    .replace(
      '- Duplicate heading entry.\n',
      '- Duplicate heading entry.\n\n### Security\n\n- First security note.\n- Second security note.\n',
    );
  assert.equal(actual, expected);
});

test('re-running a release folds both new fragments and stranded Unreleased entries into the existing release', (context) => {
  const existing = [
    '# Changelog',
    '',
    '## [Unreleased]',
    '',
    '### Added',
    '',
    '- Late addition.',
    '',
    '### Fixed',
    '',
    '- Late fix.',
    '',
    '## [0.9.0] - 2026-12-01',
    '',
    '### Fixed',
    '',
    '- Earlier fix.',
    '',
  ].join('\n');
  const root = tempDirectory(context, 'loadwise-changelog-refold-');
  fs.writeFileSync(path.join(root, 'CHANGELOG.md'), existing);
  fs.mkdirSync(path.join(root, 'changes'));
  fs.writeFileSync(path.join(root, 'changes', 'extra.md'), fragmentText('Fixed', 'Brand new fix.'));

  foldFragments(root, { version: '0.9.0', date: '2026-12-05' });
  const actual = fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8');
  assert.ok(actual.includes('## [Unreleased]\n\n## [0.9.0] - 2026-12-05\n'));
  assert.ok(actual.includes('### Added\n\n- Late addition.\n'));
  assert.ok(actual.includes('- Earlier fix.\n- Late fix.\n- Brand new fix.\n'));
  assert.deepEqual(fs.readdirSync(path.join(root, 'changes')), []);

  // Mixed content with standalone prose/custom subsection preserves unsupported lines while folding recognized sections.
  const mixed = [
    '# Changelog',
    '',
    '## [Unreleased]',
    '',
    '- Standalone note.',
    '',
    '### Fixed',
    '',
    '- Another fix.',
    '',
    '## [0.9.0] - 2026-12-01',
    '',
    '### Fixed',
    '',
    '- Earlier fix.',
    '',
  ].join('\n');
  fs.writeFileSync(path.join(root, 'CHANGELOG.md'), mixed);
  foldFragments(root, { version: '0.9.0', date: '2026-12-05' });
  const mixedActual = fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8');
  assert.ok(mixedActual.includes('## [Unreleased]\n\n- Standalone note.\n\n## [0.9.0] - 2026-12-05\n'));
  assert.ok(mixedActual.includes('- Earlier fix.\n- Another fix.\n'));
});

test('release-fragments guard verifies unfolded fragments, release heading, and empty Unreleased', async (context) => {
  const mod: unknown = await import(
    pathToFileURL(path.join(repoRoot, '.github', 'scripts', 'release-fragments.mjs')).href
  );
  assert.ok(typeof mod === 'object' && mod !== null && 'checkReleaseChangelog' in mod);
  const checkReleaseChangelog = mod.checkReleaseChangelog;
  assert.ok(typeof checkReleaseChangelog === 'function');
  const root = tempDirectory(context, 'loadwise-release-guard-');
  fs.mkdirSync(path.join(root, 'changes'));
  fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ version: '0.9.0' }));
  fs.writeFileSync(
    path.join(root, 'CHANGELOG.md'),
    '# Changelog\n\n## [Unreleased]\n\n## [0.9.0] - 2026-12-05\n\n### Fixed\n\n- Ok.\n',
  );
  assert.deepEqual(checkReleaseChangelog(root), []);

  fs.writeFileSync(path.join(root, 'changes', 'leftover.md'), fragmentText('Fixed', 'Leftover.'));
  assert.match(checkReleaseChangelog(root).join('\n'), /Unfolded changelog fragments: leftover\.md/);
  fs.rmSync(path.join(root, 'changes', 'leftover.md'));

  fs.writeFileSync(
    path.join(root, 'CHANGELOG.md'),
    '# Changelog\n\n## [Unreleased]\n\nStranded prose note.\n\n## [0.8.0] - 2026-11-01\n',
  );
  const errors = checkReleaseChangelog(root).join('\n');
  assert.match(errors, /missing the "## \[0\.9\.0\]"/);
  assert.match(errors, /still has entries under "## \[Unreleased\]"/);
});

test('keeps a later paragraph of an entry inside its bullet, with a blank line before the next entry', (context) => {
  const root = project(context, {
    'a-long.md': fragmentText('Fixed', 'First paragraph.\n\nSecond paragraph.'),
    'b-short.md': fragmentText('Fixed', 'Next entry.'),
  });

  foldFragments(root);

  const changelog = fs.readFileSync(path.join(root, 'CHANGELOG.md'), 'utf8');
  assert.ok(changelog.includes('- First paragraph.\n\n  Second paragraph.\n\n- Next entry.\n'), changelog);
});

test('the oldest release in the changelog compares with the newest archived one', () => {
  const generated = releaseLinks(sampleChangelog, new Set(['v1.0.0']), '0.9.0');
  assert.match(generated, /\[1\.0\.0\]: .*\/compare\/v0\.9\.0\.\.\.v1\.0\.0/);
});
