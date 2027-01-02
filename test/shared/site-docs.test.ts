// Fails when the Mintlify docs site in docs/ drifts from the rule pages or holds a page Mintlify cannot parse.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { packageRoot } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';
import {
  SITE_CONFIG,
  SITE_DIR,
  SITE_RULES_TAB,
  escapeMdx,
  parsePage,
  readPages,
  renderReadme,
  renderSiteConfig,
  renderSitePages,
  ruleDocMode,
  siteGuideFiles,
  writeRuleDoc,
} from '../../scripts/rule-docs.js';

const root = packageRoot;
const siteDir = path.join(root, SITE_DIR);
const configPath = path.join(root, SITE_CONFIG);
const configText = fs.readFileSync(configPath, 'utf8').replaceAll('\r\n', '\n');
const readme = fs.readFileSync(path.join(root, 'README.md'), 'utf8').replaceAll('\r\n', '\n');
const ruleFiles = readPages(root);
const rulePages = ruleFiles.map(({ page }) => page);
const guideFiles = siteGuideFiles(root);
const readSitePage = (name: string): string =>
  fs.readFileSync(path.join(siteDir, name), 'utf8').replaceAll('\r\n', '\n');

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

// Every page path in a navigation subtree, in order.
function navigationPages(node: unknown): string[] {
  if (typeof node === 'string') return [node];
  if (Array.isArray(node)) return node.flatMap(navigationPages);
  if (!isRecord(node)) return [];
  return [node.pages, node.groups, node.tabs].flatMap(navigationPages);
}

const config: unknown = JSON.parse(configText);
const navigation = isRecord(config) ? config.navigation : undefined;
const tabs: unknown[] = isRecord(navigation) && Array.isArray(navigation.tabs) ? navigation.tabs : [];
const rulesTab = tabs.find((tab) => isRecord(tab) && tab.tab === SITE_RULES_TAB);
const allNavigationPages = navigationPages(navigation);

const pageExists = (page: string): boolean =>
  ['.mdx', '.md'].some((extension) => fs.existsSync(path.join(siteDir, `${page}${extension}`)));

test('rule pages reject unclosed related-rule lists', () => {
  assert.throws(() => parsePage('example.md', '---\nrelated: [one, two\n---\ntext'), /Unterminated frontmatter list/);
});

test('rule pages reject duplicate frontmatter keys', () => {
  const entry = ruleFiles.find(({ page }) => page.id === 'large-module');
  assert.ok(entry);
  const duplicate = entry.source.replace('impact:', 'impact: high\r\nimpact:');
  assert.throws(() => parsePage(entry.file, duplicate), /duplicate frontmatter key "impact"/);
});

test('only the default docs command writes files', () => {
  assert.equal(ruleDocMode([]), 'write');
  assert.equal(ruleDocMode(['--check']), 'check');
  assert.equal(ruleDocMode(['--help']), 'help');
  for (const args of [['--chek'], ['--dry-run'], ['check'], ['--check', '--bad']]) {
    assert.throws(() => ruleDocMode(args), /Unknown option|Unexpected argument/);
  }
});

test('every page in the docs site navigation exists', () => {
  assert.ok(allNavigationPages.length > 0, `could not read the navigation of ${SITE_CONFIG}`);
  assert.deepEqual(
    allNavigationPages.filter((page) => !pageExists(page)),
    [],
  );
});

test('the Rules tab lists every rule page exactly once and nothing else', () => {
  const listed = navigationPages(rulesTab);
  const expected = ruleFiles.map(({ file }) => `rules/${file.slice(0, -3)}`);
  assert.deepEqual(
    expected.filter((page) => !listed.includes(page)),
    [],
    'rule pages missing from the Rules tab',
  );
  assert.deepEqual(
    listed.filter((page) => !expected.includes(page)),
    [],
    'Rules tab entries without a rule page',
  );
  assert.equal(new Set(listed).size, listed.length, 'a rule page is listed twice');
});

test('categorized rule pages have redirects from their former flat routes', () => {
  assert.ok(isRecord(config) && Array.isArray(config.redirects));
  const expected = ruleFiles
    .filter(({ file }) => file.includes('/'))
    .map(({ file, page }) => ({
      source: `/rules/${page.id}`,
      destination: `/rules/${file.slice(0, -3)}`,
    }));
  assert.ok(expected.length > 0);
  for (const redirect of expected) {
    assert.deepEqual(
      config.redirects.filter((entry: unknown) => isRecord(entry) && entry.source === redirect.source),
      [redirect],
    );
    assert.ok(pageExists(redirect.destination.slice(1)));
  }
});

test('former GitHub paths link to the categorized files and stay out of the Mintlify site', () => {
  const aliases = fs
    .readdirSync(path.join(siteDir, 'rules'), { withFileTypes: true })
    .filter((entry) => entry.isFile() && entry.name.endsWith('.md'))
    .map(({ name }) => `rules/${name}`)
    .filter((file) => readSitePage(file).startsWith('<!-- loadwise:rule-alias -->'))
    .sort();
  const ignoredAliases = readSitePage('.mintignore')
    .split('\n')
    .filter((line) => /^\/rules\/[a-z0-9-]+\.md$/.test(line))
    .map((line) => line.slice(1))
    .sort();
  assert.deepEqual(ignoredAliases, aliases);
  assert.ok(aliases.length > 0);
  for (const alias of aliases) {
    const id = path.posix.basename(alias, '.md');
    const target = ruleFiles.find(({ page }) => page.id === id)?.file;
    assert.ok(target && target.includes('/'), `${alias} needs a categorized rule page`);
    assert.equal(readSitePage(alias), `<!-- loadwise:rule-alias -->\n\n[Read the \`${id}\` rule](${target}).\n`);
  }
});

test('every guide page is in the navigation', () => {
  const listed = new Set(allNavigationPages);
  assert.deepEqual(
    guideFiles.filter((name) => !listed.has(name.replace(/\.mdx$/, ''))),
    [],
  );
});

// A markdown link destination starting with /, up to its anchor, query or closing parenthesis.
const SITE_LINK_PATTERN = /\]\((\/[^)#?\s]*)[^)\s]*\)/g;

test('every site-relative link in a guide page points at a page', () => {
  const broken = guideFiles.flatMap((name) =>
    [...readSitePage(name).matchAll(SITE_LINK_PATTERN)]
      .map((match) => match[1].slice(1))
      .filter((target) => !pageExists(target === '' ? 'index' : target))
      .map((target) => `${name}: /${target}`),
  );
  assert.deepEqual(broken, []);
});

test('the Rules tab and the guide page rule lists are generated from the rule pages', async () => {
  const generatedConfig = await renderSiteConfig(configPath, configText, readme, rulePages);
  assert.equal(generatedConfig, configText, `${SITE_CONFIG} is stale. Run: npm run docs:rules`);
  const stalePages = [...(await renderSitePages(root, rulePages))]
    .filter(([name, { text }]) => readSitePage(name) !== text)
    .map(([name]) => name);
  assert.deepEqual(stalePages, [], 'guide page rule lists are stale. Run: npm run docs:rules');
});

test('README and guide generation reject nested and unpaired rule markers before replacing text', async (context) => {
  const project = tempProject(context, { 'docs/rules.mdx': '' });
  const page = rulePages.find((rule) => rule.id === 'large-module');
  assert.ok(page);
  const start = 'loadwise:rules:start checker=maintainability group=what-gets-checked';
  const end = 'loadwise:rules:end';
  const readmePath = path.join(project, 'README.md');
  const guidePath = path.join(project, 'docs/rules.mdx');
  for (const markers of [
    [start, '## Authored text', start, end],
    [start, end, end],
    [start, end, start],
  ]) {
    const markdown = markers.map((line) => (line.startsWith('#') ? line : `<!-- ${line} -->`)).join('\n');
    const guide = markers.map((line) => (line.startsWith('#') ? line : `{/* ${line} */}`)).join('\n');
    await assert.rejects(renderReadme(readmePath, markdown, [page]), /nested or unpaired rule markers/);
    fs.writeFileSync(guidePath, guide);
    await assert.rejects(renderSitePages(project, [page]), /nested or unpaired rule markers/);
  }
});

test('rule generation skips unrelated guides and preserves edits saved during rendering', async (context) => {
  const project = tempProject(context, {
    'docs/guide.mdx': '##   Keep  author formatting\n',
    'docs/rules.mdx': [
      '{/* loadwise:rules:start checker=maintainability group=what-gets-checked */}',
      'stale list',
      '{/* loadwise:rules:end */}',
      '',
    ].join('\r\n'),
  });
  const page = rulePages.find((rule) => rule.id === 'large-module');
  assert.ok(page);
  const generated = await renderSitePages(project, [page]);
  assert.deepEqual([...generated.keys()], ['rules.mdx']);
  const rendered = generated.get('rules.mdx');
  assert.ok(rendered);
  assert.ok(rendered.text.includes('large-module'));
  const filename = path.join(project, SITE_DIR, 'rules.mdx');
  assert.equal(rendered.source, fs.readFileSync(filename, 'utf8'));
  fs.writeFileSync(filename, 'Author edit');
  assert.throws(() => writeRuleDoc(filename, rendered), /changed during generation/);
  assert.equal(fs.readFileSync(filename, 'utf8'), 'Author edit');
});

const FRONTMATTER_PATTERN = /^---\n([\s\S]*?)\n---\n/;

const FENCE_OPENING_PATTERN = /^ {0,3}(`{3,}|~{3,})(.*)$/;

// Splits a page into the lines outside fenced code and whether a fence is left open. A fence closes only on
// the same character, at least as long as the opening one, with nothing else on the line.
function scanFences(text: string): { outside: string; unclosed: boolean } {
  const outside: string[] = [];
  let opening: string | undefined;
  for (const line of text.split('\n')) {
    if (opening === undefined) {
      const match = FENCE_OPENING_PATTERN.exec(line);
      const isFence = match !== null && !(match[1].startsWith('`') && match[2].includes('`'));
      if (isFence) opening = match[1];
      else outside.push(line);
      continue;
    }
    const closing = /^ {0,3}(`+|~+)[ \t]*$/.exec(line)?.[1];
    if (closing !== undefined && closing[0] === opening[0] && closing.length >= opening.length) opening = undefined;
  }
  return { outside: outside.join('\n'), unclosed: opening !== undefined };
}

// Text outside fenced code, inline code and MDX comments, with escaped characters removed.
const prose = (text: string): string =>
  scanFences(text.replace(FRONTMATTER_PATTERN, ''))
    .outside.replaceAll(/`[^`\n]*`/g, '')
    .replaceAll(/\{\/\*[\s\S]*?\*\/\}/g, '')
    .replaceAll(/^import \{ StepViewer \} from '\/snippets\/step-viewer\.jsx';$/gm, '')
    .replaceAll(/<StepViewer\s[\s\S]*?\/>/g, '')
    .replaceAll(/\\[<{}]/g, '');

test('every site page has frontmatter with a title and a description and closes its code fences', () => {
  const pageFiles = [...guideFiles, ...ruleFiles.map(({ file }) => `rules/${file}`)];
  const problems = pageFiles.flatMap((name) => {
    const text = readSitePage(name);
    const frontmatter = FRONTMATTER_PATTERN.exec(text)?.[1] ?? '';
    const wrong = ['title', 'description']
      .filter((key) => !new RegExp(`^${key}: \\S`, 'm').test(frontmatter))
      .map((key) => `${name}: no ${key}`);
    if (scanFences(text).unclosed) wrong.push(`${name}: unclosed code fence`);
    return wrong;
  });
  assert.deepEqual(problems, []);
});

// MDX parses < and { as JSX and expressions, so README anchors, HTML comments and bare markup break the build.
test('guide pages have no HTML comments, anchors or bare < and { outside code', () => {
  const problems = guideFiles.flatMap((name) => {
    const text = prose(readSitePage(name));
    const wrong: string[] = [];
    if (text.includes('<!--')) wrong.push(`${name}: HTML comment`);
    if (text.includes('<a id')) wrong.push(`${name}: anchor`);
    if (/[<{]/.test(text)) wrong.push(`${name}: bare < or {`);
    return wrong;
  });
  assert.deepEqual(problems, []);
});

test('a longer fence holds a shorter fence with braces inside and an unfinished one is reported', () => {
  const nested = ['````md', '```js', 'const value = {};', '```', '````', 'plain text'].join('\n');
  assert.deepEqual(scanFences(nested), { outside: 'plain text', unclosed: false });
  assert.equal(prose(nested).includes('{'), false);
  assert.equal(scanFences(['````', '```', 'text'].join('\n')).unclosed, true);
});

test('escapeMdx escapes underscores and markup outside inline code only', () => {
  assert.equal(escapeMdx('reads NEXT_PUBLIC_ and a\\<b'), 'reads NEXT\\_PUBLIC\\_ and a\\\\\\<b');
  assert.equal(escapeMdx('keeps `A_B <c>` but escapes [x]'), 'keeps `A_B <c>` but escapes \\[x\\]');
});
