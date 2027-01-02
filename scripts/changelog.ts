// Folds the changelog fragments in changes/ into the [Unreleased] section of CHANGELOG.md and deletes them.
// Usage: npm run changelog [-- X.Y.Z]. With a release version it also starts the `## [X.Y.Z]` heading
// below [Unreleased] and writes that version's link. The format is described in changes/README.md.

import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { packageRoot } from '../lib/shared/package-root.js';
import { writeFileAtomic } from '../lib/shared/system/atomic-write.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { requireProgram } from './find-program.js';

// Keep a Changelog order, used to place a heading that [Unreleased] does not have yet.
const SECTIONS = ['Added', 'Changed', 'Deprecated', 'Removed', 'Fixed', 'Security'] as const;
type Section = (typeof SECTIONS)[number];

const UNRELEASED_HEADING = '## [Unreleased]';
const FRAGMENT_README = 'README.md';
const FRONTMATTER_PATTERN = /^---\r?\n([\s\S]*?)\r?\n---\r?\n([\s\S]*)$/;
// Notes of older releases moved here; its newest version is the one the oldest release in CHANGELOG.md compares with.
const ARCHIVE_PATH = 'docs/changelog/0.1-0.12.md';
const RELEASE_LINKS_START = '<!-- loadwise:release-links:start -->';
const RELEASE_LINKS_END = '<!-- loadwise:release-links:end -->';
const RELEASE_HEADING = /^## \[([0-9]+\.[0-9]+\.[0-9]+(?:-[\w.-]+)?)\]/gm;
const RELEASE_REFERENCE = /^\[([0-9]+\.[0-9]+\.[0-9]+(?:-[\w.-]+)?)\]: /gm;
const RELEASE_REPOSITORY = 'https://github.com/loadwise-dev/loadwise';
const RELEASE_VERSION = /^[0-9]+\.[0-9]+\.[0-9]+(?:-[\w.-]+)?$/;

interface Fragment {
  section: Section;
  entries: string;
}

interface Release {
  version: string;
  /** The release date as YYYY-MM-DD. */
  date: string;
}

const isSection = (value: string): value is Section => SECTIONS.some((section) => section === value);

function parseFragment(name: string, text: string): Fragment {
  const match = FRONTMATTER_PATTERN.exec(text);
  if (!match) throw new Error(`${name}: expected frontmatter with "section: <name>" between --- lines`);
  const value = /^section:(.*)$/m.exec(match[1])?.[1] ?? '';
  let start = 0;
  while (value[start] === ' ' || value[start] === '\t') start++;
  let end = value.length;
  while (value[end - 1] === ' ' || value[end - 1] === '\t') end--;
  const section = value.slice(start, end);
  if (!isSection(section)) {
    throw new Error(`${name}: unknown section "${section}", use one of ${SECTIONS.join(', ')}`);
  }
  const body = match[2].replaceAll('\r\n', '\n').trim();
  if (!body) throw new Error(`${name}: the entry text is empty`);
  // A body that is not already a bullet list is one entry; a list keeps its bullets as written. Later paragraphs of
  // one entry are indented so they stay inside its bullet.
  return { section, entries: body.startsWith('- ') ? body : `- ${body.replaceAll(/\n(?=[^\n])/g, '\n  ')}` };
}

function readFragments(changesDir: string): { name: string; fragment: Fragment }[] {
  if (!fs.existsSync(changesDir)) return [];
  return fs
    .readdirSync(changesDir)
    .filter((name) => name.endsWith('.md') && name !== FRAGMENT_README)
    .sort()
    .map((name) => ({ name, fragment: parseFragment(name, fs.readFileSync(path.join(changesDir, name), 'utf8')) }));
}

// Inserts the entries after the last entry of the section's first heading under `targetPrefix`,
// creating the heading in Keep a Changelog order if missing.
function addToHeading(lines: string[], targetPrefix: string, { section, entries }: Fragment): void {
  const start = lines.findIndex((line) => line === targetPrefix || line.startsWith(`${targetPrefix} `));
  if (start === -1) throw new Error(`CHANGELOG.md has no "${targetPrefix}" heading`);
  let end = lines.findIndex((line, index) => index > start && (line.startsWith('## ') || line === RELEASE_LINKS_START));
  if (end === -1) end = lines.length;
  // Older changelogs can have a plain footer without the generated block markers.
  for (let index = end - 1; index > start; index--) {
    if (!lines[index].trim()) continue;
    if (!/^\[[^\]]+\]:\s/.test(lines[index])) break;
    end = index;
  }

  const headings: { section: string; index: number }[] = [];
  for (let index = start + 1; index < end; index++) {
    if (lines[index].startsWith('### ')) headings.push({ section: lines[index].slice(4).trim(), index });
  }

  const existing = headings.find((heading) => heading.section === section);
  if (existing) {
    const next = headings.find((heading) => heading.index > existing.index);
    let last = (next?.index ?? end) - 1;
    while (lines[last].trim() === '') last--;
    lines.splice(last + 1, 0, ...entries.split(/\r?\n/));
    return;
  }

  const later = headings.find(
    (heading) => SECTIONS.findIndex((name) => name === heading.section) > SECTIONS.indexOf(section),
  );
  const insertAt = later?.index ?? end;
  const block = [`### ${section}`, '', ...entries.split(/\r?\n/), ''];
  if (!later) {
    // Appended at the end of the section: keep one blank line before it and before the next release heading.
    let last = insertAt - 1;
    while (lines[last].trim() === '') last--;
    lines.splice(last + 1, insertAt - last - 1, '', ...block);
    return;
  }
  lines.splice(insertAt, 0, ...block);
}

// Prettier, which the release's format check runs, wants a blank line after an entry of several paragraphs.
function separateLongEntries(lines: string[]): void {
  for (let index = lines.length - 1; index > 1; index--) {
    if (lines[index].startsWith('- ') && lines[index - 1].startsWith('  ') && lines[index - 2] === '') {
      lines.splice(index, 0, '');
    }
  }
}

// Extracts any existing subsections from [Unreleased] so they can be folded into an existing release.
function extractUnreleasedFragments(lines: string[]): Fragment[] {
  const start = lines.indexOf(UNRELEASED_HEADING);
  if (start === -1) return [];
  let end = lines.findIndex((line, index) => index > start && line.startsWith('## '));
  if (end === -1) end = lines.length;
  const extracted: Fragment[] = [];
  const kept: string[] = [];
  let currentSection: Section | undefined;
  let currentLines: string[] = [];
  const flush = () => {
    if (currentSection) {
      const body = currentLines.join('\n').trim();
      if (body) extracted.push({ section: currentSection, entries: body });
    } else {
      kept.push(...currentLines);
    }
    currentLines = [];
  };
  for (let index = start + 1; index < end; index++) {
    const line = lines[index];
    if (line.startsWith('### ')) {
      flush();
      const name = line.slice(4).trim();
      currentSection = isSection(name) ? name : undefined;
      if (!currentSection) currentLines.push(line);
    } else {
      currentLines.push(line);
    }
  }
  flush();
  if (extracted.length > 0) {
    const trimmed = kept.join('\n').trim();
    lines.splice(start + 1, end - start - 1, ...(trimmed ? ['', trimmed, ''] : ['']));
  }
  return extracted;
}

// Starts the release heading below [Unreleased], so the folded notes become the release's notes.
function startRelease(lines: string[], { version, date }: Release): void {
  if (lines.some((line) => line.startsWith(`## [${version}]`))) return;
  const start = lines.indexOf(UNRELEASED_HEADING);
  if (start === -1) throw new Error(`CHANGELOG.md has no "${UNRELEASED_HEADING}" heading`);
  lines.splice(start + 1, 0, '', `## [${version}] - ${date}`);
}

function foldFragments(rootDir: string, release?: Release): string[] {
  const changelogPath = path.join(rootDir, 'CHANGELOG.md');
  const changesDir = path.join(rootDir, 'changes');
  const fragments = readFragments(changesDir);
  if (fragments.length === 0 && !fs.existsSync(changelogPath)) return [];

  const original = fs.readFileSync(changelogPath, 'utf8');
  const lines = original.split(/\r?\n/);
  const releasePrefix = release ? `## [${release.version}]` : undefined;
  const existingReleaseIndex = releasePrefix
    ? lines.findIndex((line) => line === releasePrefix || line.startsWith(`${releasePrefix} `))
    : -1;
  if (release && releasePrefix && existingReleaseIndex !== -1) {
    lines[existingReleaseIndex] = `${releasePrefix} - ${release.date}`;
    for (const stranded of extractUnreleasedFragments(lines)) addToHeading(lines, releasePrefix, stranded);
    for (const { fragment } of fragments) addToHeading(lines, releasePrefix, fragment);
  } else {
    for (const { fragment } of fragments) addToHeading(lines, UNRELEASED_HEADING, fragment);
    if (release) startRelease(lines, release);
  }
  separateLongEntries(lines);
  const gitTimeoutMs = 60_000;
  const tags = spawnSync(requireProgram('git'), ['tag', '--list', 'v*'], {
    timeout: gitTimeoutMs,
    cwd: rootDir,
    encoding: 'utf8',
    windowsHide: true,
  });
  const text = lines.join('\n');
  let updated = text;
  if (tags.status === 0) {
    const knownTags = new Set(tags.stdout.trim().split(/\r?\n/));
    // The release tag is pushed after the release pull request merges, so its links are written ahead of it.
    if (release) knownTags.add(`v${release.version}`);
    updated = releaseLinks(text, knownTags, newestArchivedVersion(rootDir));
  }
  if (updated !== original) writeFileAtomic(changelogPath, updated);
  for (const { name } of fragments) fs.rmSync(path.join(changesDir, name));
  return fragments.map(({ name }) => name);
}

function newestArchivedVersion(rootDir: string): string | undefined {
  const archive = path.join(rootDir, ARCHIVE_PATH);
  if (!fs.existsSync(archive)) return undefined;
  return [...fs.readFileSync(archive, 'utf8').matchAll(RELEASE_HEADING)][0]?.[1];
}

function releaseLinks(text: string, tags: ReadonlySet<string>, archived?: string): string {
  const knownTags = new Set(tags);
  const previousBlock = text.indexOf(RELEASE_LINKS_START);
  const previousEnd = text.indexOf(RELEASE_LINKS_END, previousBlock + RELEASE_LINKS_START.length);
  if (previousBlock >= 0 && previousEnd >= 0) {
    const previousLinks = text.slice(previousBlock, previousEnd);
    // A shallow checkout can lack tags that the existing block already verified.
    for (const [, version] of previousLinks.matchAll(RELEASE_REFERENCE)) knownTags.add(`v${version}`);
  }
  const versions = [...text.matchAll(RELEASE_HEADING)]
    .map((match) => match[1])
    .filter((version) => knownTags.has(`v${version}`));
  if (!versions.length) return text;
  const latest = versions[0];
  const links = versions.map((version, index) => {
    const older = versions[index + 1] ?? archived;
    return `[${version}]: ${RELEASE_REPOSITORY}/${older ? `compare/v${older}...v${version}` : `releases/tag/v${version}`}`;
  });
  const block = [
    RELEASE_LINKS_START,
    '',
    `[Unreleased]: ${RELEASE_REPOSITORY}/compare/v${latest}...main`,
    ...links,
    '',
    RELEASE_LINKS_END,
  ].join('\n');
  if (previousBlock >= 0 && previousEnd >= 0) {
    return text.slice(0, previousBlock) + block + text.slice(previousEnd + RELEASE_LINKS_END.length);
  }
  return text.trimEnd() + '\n\n' + block + '\n';
}

// Reads the optional release version and checks it against package.json, so the version is bumped first.
function releaseFromArguments(args: readonly string[]): Release | undefined {
  const [version] = args;
  if (version === undefined) return undefined;
  if (!RELEASE_VERSION.test(version)) throw new Error(`"${version}" is not a release version such as 1.2.3`);
  const manifest: unknown = JSON.parse(fs.readFileSync(path.join(packageRoot, 'package.json'), 'utf8'));
  const packageVersion = isRecord(manifest) ? manifest.version : undefined;
  if (packageVersion !== version) {
    throw new Error(`package.json has version ${String(packageVersion)}; bump it to ${version} first`);
  }
  return { version, date: new Date().toISOString().slice(0, 10) };
}

function main(): number {
  try {
    const folded = foldFragments(packageRoot, releaseFromArguments(process.argv.slice(2)));
    console.log(
      folded.length === 0
        ? 'No changelog fragments to fold.'
        : `Folded ${folded.length} fragment(s): ${folded.join(', ')}`,
    );
    return 0;
  } catch (error) {
    console.error(error instanceof Error ? error.message : String(error));
    return 1;
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) process.exitCode = main();

export { parseFragment, readFragments, foldFragments, releaseFromArguments, releaseLinks };
