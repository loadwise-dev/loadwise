// Fails when README.md, `loadwise --help` or package.json `files` drift apart.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import {
  CHECKERS,
  RULE_DOCS_DIR,
  isChecker,
  isFixable,
  readPages,
  readRegistry,
  renderReadme,
  renderRuleExamples,
  writeRuleDoc,
} from '../../scripts/rule-docs.js';
import { releaseDocs } from '../../scripts/release-docs.js';
import { runNpm } from '../../scripts/pack-smoke.js';
import { repositoryUrl, ruleDocUrl } from '../../lib/shared/reporting/rule-docs.js';
import { packagePath, packageRoot } from '../../lib/shared/package-root.js';
import { checkerSubcommands } from '../../lib/shared/system/checker-subcommands.js';
import { parseConfigFile, ruleOptionSchemas } from '../../lib/shared/config.js';
import { tempProject } from './temp-project.js';

const root = packageRoot;
const binEntry = path.join(root, 'dist/bin/loadwise.js');
const readme = fs.readFileSync(path.join(root, 'README.md'), 'utf8').replaceAll('\r\n', '\n');
const packageJson: { files: string[] } = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));

test('the Zed license and public copyright notices match the root license', () => {
  const license = fs.readFileSync(path.join(root, 'LICENSE'), 'utf8');
  assert.equal(fs.readFileSync(path.join(root, 'integrations/zed/LICENSE'), 'utf8'), license);
  const notice = license.match(/^\s*Copyright (\d{4}(?:-\d{4})? .+)$/m);
  assert.ok(notice, 'missing copyright notice in LICENSE');
  const footer = `Copyright © ${notice[1]}.`;
  assert.ok(readme.includes(footer), 'README copyright differs from LICENSE');
  const homepage = fs.readFileSync(path.join(root, 'docs/index.mdx'), 'utf8');
  assert.ok(homepage.includes(footer), 'docs copyright differs from LICENSE');
});

test('the README covers the commands in root, scan, fix, and agent help', () => {
  const helpText = [[], ['check'], ['fix'], ['agent']]
    .map((command) => {
      const result = spawnSync(process.execPath, [binEntry, ...command, '--help'], { encoding: 'utf8' });
      assert.equal(result.status, 0, result.stderr);
      return result.stdout;
    })
    .join('\n');
  const flags = new Set(helpText.match(/--[a-z][a-z-]*/g));
  const commands = new Set([...helpText.matchAll(/^ {2}(loadwise(?: [a-z]+)+)/gm)].map((match) => match[1]));
  assert.ok(flags.size >= 8 && commands.size >= 4, 'could not parse --help');
  const missing = [...flags, ...commands].filter((name) => !readme.includes(name));
  assert.deepEqual(missing, [], `README does not mention: ${missing.join(', ')}`);
});

test('editor setup selectors appear in the guide’s Setup name column', () => {
  const result = spawnSync(process.execPath, [binEntry, 'editor', 'setup', '--help'], { encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const selectors = [...result.stdout.matchAll(/^  ([\w-]+(?:, [\w-]+)*) {2,}\S/gm)].flatMap((row) =>
    row[1].split(', '),
  );
  assert.ok(selectors.length, 'could not read editor selectors from --help');

  const lines = fs.readFileSync(path.join(root, 'docs/editor.mdx'), 'utf8').split(/\r?\n/);
  const header = lines.findIndex(
    (line) => line.startsWith('|') && line.split('|').some((cell) => cell.trim() === 'Setup name'),
  );
  assert.notEqual(header, -1, 'missing Setup name table');
  const column = lines[header].split('|').findIndex((cell) => cell.trim() === 'Setup name');
  const documented = new Set<string>();
  for (const line of lines.slice(header + 2)) {
    if (!line.startsWith('|')) break;
    for (const match of line.split('|')[column].matchAll(/`([\w-]+)`/g)) documented.add(match[1]);
  }
  const missing = selectors.filter((selector) => !documented.has(selector));
  assert.deepEqual(missing, [], `Setup name column is missing: ${missing.join(', ')}`);
});

test('the quick start stays read-only and the fix modes agree with the command guide', () => {
  const commands = fs.readFileSync(path.join(root, 'docs/commands.mdx'), 'utf8');
  const firstBlock = readme.split('## Quick start')[1].split('```sh')[1].split('```')[0];
  const examples = firstBlock
    .trim()
    .split(/\r?\n/)
    .map((line) => line.split('#')[0].trim());
  assert.deepEqual(examples, [
    'npx loadwise check',
    'npx loadwise explain service-query-in-loop',
    'npx loadwise explain --list --checker perf',
    'npx loadwise fix',
  ]);
  const fixModes = (source: string) =>
    source
      .split(/\r?\n/)
      .filter((line) => line.startsWith('| `loadwise fix'))
      .map((line) => line.split('|').map((cell) => cell.trim()));
  const modes = fixModes(readme);
  assert.equal(modes.length, 6);
  assert.deepEqual(modes, fixModes(commands));
  assert.ok(modes.some((row) => row[1] === '`loadwise fix --all`' && row[2].includes('requiresExplicitSelection')));
});

test('the editor keeps the Comments panel from opening by itself', () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(root, 'editor/package.json'), 'utf8'));
  assert.deepEqual(manifest.contributes.configurationDefaults, { 'comments.openView': 'never' });
});

test('the editor settings table includes every desktop preference and its default', () => {
  const guide = fs.readFileSync(path.join(root, 'docs/editor.mdx'), 'utf8');
  const manifest = JSON.parse(fs.readFileSync(path.join(root, 'editor/package.json'), 'utf8'));
  const preferences: Record<string, { default: string | boolean }> = manifest.contributes.configuration.properties;
  for (const [name, preference] of Object.entries(preferences)) {
    const key = name.slice('loadwise.'.length);
    const row = guide.split(/\r?\n/).find((line) => line.startsWith('| `' + key + '`'));
    assert.ok(row, name);
    assert.equal(row.split('|')[2].trim(), '`' + JSON.stringify(preference.default) + '`', name);
  }
});

test('the package minimum Node.js version matches the workflow smoke test and contributor notes', () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
  const minimum = manifest.engines.node.replace(/^>=/, '');
  const workflow = fs.readFileSync(path.join(root, '.github/workflows/check.yml'), 'utf8');
  const smokeTest = workflow.split('  node-minimum:')[1].split(/\n  [\w-]+:/)[0];
  assert.equal(smokeTest.match(/node-version:\s*(\S+)/)?.[1], minimum);
  assert.ok(readme.includes('Node.js ' + minimum));
  assert.ok(fs.readFileSync(path.join(root, '.github/dependabot.yml'), 'utf8').includes(manifest.engines.node));
});

test('the README names no retired command or package', () => {
  const retired = readme.match(/warden-backend|warden-maint/gi) ?? [];
  assert.deepEqual(retired, []);
});

function runtimeRequires(entryFile: string, seen = new Set<string>()): Set<string> {
  if (seen.has(entryFile)) return seen;
  seen.add(entryFile);
  const source = fs.readFileSync(entryFile, 'utf8');
  const relativeLiterals = [...source.matchAll(/['"](\.{1,2}\/[\w./-]+)['"]/g)].map((match) => match[1]);
  // Assets kept at the package root, such as the polyglot rule files, are named from it.
  for (const [, asset] of source.matchAll(/packagePath\('([\w./-]+\.\w+)'\)/g)) seen.add(path.join(root, asset));
  for (const literal of relativeLiterals) {
    const target = [literal, `${literal}.js`, `${literal}/index.js`, `${literal}.cjs`, `${literal}/index.cjs`]
      .map((candidate) => path.resolve(path.dirname(entryFile), candidate))
      .find((candidate) => fs.existsSync(candidate) && fs.statSync(candidate).isFile());
    if (target?.endsWith('.js') || target?.endsWith('.cjs')) runtimeRequires(target, seen);
    else if (target) seen.add(target);
  }
  return seen;
}

test('package.json files covers every runtime require reachable from bin/', () => {
  const entries = fs
    .readdirSync(path.join(root, 'dist', 'bin'))
    .filter((name) => name.endsWith('.js') || name.endsWith('.cjs'))
    .map((name) => path.join(root, 'dist', 'bin', name));
  const reachable = entries.flatMap((entry) => [...runtimeRequires(entry)]);
  assert.ok(
    reachable.some((file) => file.includes(path.join('lib', 'shared', 'agent'))),
    'bin reaches the agent commands',
  );
  const missing = reachable.filter((file) => !fs.existsSync(file)).map((file) => path.relative(root, file));
  assert.deepEqual(missing, [], `missing runtime files: ${missing.join(', ')}`);
  const patterns = packageJson.files.map((entry) => entry.replace(/\/$/, ''));
  const uncovered = reachable
    .map((file) => path.relative(root, file).split(path.sep).join('/'))
    .filter(
      (file) =>
        file !== 'package.json' && !patterns.some((pattern) => file === pattern || file.startsWith(`${pattern}/`)),
    );
  assert.deepEqual(uncovered, [], `not shipped by package.json files: ${uncovered.join(', ')}`);
});

const registry = readRegistry();
const pages = readPages(root);
const pageById = new Map(pages.map(({ page }) => [page.id, page]));
const ruleIds = registry.map((record) => record.id);

test('rule page configuration examples use supported settings', () => {
  for (const { page } of pages) {
    const configuration = page.body.split(/^## Configuration\r?$/m)[1]?.split(/^## /m)[0] ?? '';
    for (const [, source] of configuration.matchAll(/```json\s*\n([\s\S]*?)\r?\n```/g)) {
      assert.doesNotThrow(() => parseConfigFile('loadwise.config.json', source), page.id);
    }
  }
});

test('a rule page has at most one default visibility notice in What it flags', () => {
  for (const { page } of pages) {
    const flags = page.body.replaceAll('\r\n', '\n').split('## What it flags\n')[1]?.split('\n## ')[0];
    const notices = flags?.match(/^This rule is (?:shown|hidden) by default\b/gm) ?? [];
    assert.ok(notices.length <= 1, `Duplicate visibility notice for ${page.id}`);
  }
});

test('every supported rule option is described on its canonical rule page', () => {
  // Older configurations accept these keys even though they do not change detection.
  const compatibilityOnly = new Set([
    'graphql-batching-unbounded.maxBatchSize',
    'graphql-query-depth-unbounded.maxDepth',
  ]);
  if (ruleOptionSchemas['bcrypt-low-cost']?.minCost?.max === undefined)
    compatibilityOnly.add('bcrypt-low-cost.minCost');
  const undocumented = Object.entries(ruleOptionSchemas).flatMap(([ruleId, options]) =>
    Object.keys(options)
      .filter(
        (key) => !compatibilityOnly.has(`${ruleId}.${key}`) && !pageById.get(ruleId)?.body.includes('`' + key + '`'),
      )
      .map((key) => `${ruleId}.${key}`),
  );
  assert.deepEqual(undocumented, []);
});

test('every registered rule id has a page and every page has a registered rule id', () => {
  assert.deepEqual(
    ruleIds.filter((ruleId) => !pageById.has(ruleId)),
    [],
  );
  const registered = new Set(ruleIds);
  assert.deepEqual(
    pages.filter(({ page }) => !registered.has(page.id)).map(({ file }) => file),
    [],
  );
});

test('the shared fix registry does not leave inline edits documented as manual', () => {
  // The tables the Go engine embeds name every rule with a fix generator.
  const finishData: { sitefix: { javaScriptRules: string[] }; maint: { fixRuleIds: string[] } } = JSON.parse(
    fs.readFileSync(packagePath('engine/internal/finish/data/finish-data.json'), 'utf8'),
  );
  const ids = [...finishData.sitefix.javaScriptRules, ...finishData.maint.fixRuleIds];
  assert.ok(ids.includes('var-declaration'));
  const mismatches = ids.filter((id) => pageById.get(id)?.fixable !== 'inline');
  assert.deepEqual(mismatches, []);
});

test('each rule page matches the registry', () => {
  const mismatches = registry.flatMap((record) => {
    const page = pageById.get(record.id);
    if (!page) return [];
    const fields = [
      ['title', page.title, record.id],
      ['checker', page.checker, record.checker],
      ['impact', page.impact, record.impact],
      ['description', page.description, record.description],
    ] as const;
    const wrong = fields.filter(([, actual, expected]) => actual !== expected).map(([name]) => `${record.id}: ${name}`);
    if (!isChecker(page.checker)) wrong.push(`${record.id}: unknown checker`);
    if (!isFixable(page.fixable)) wrong.push(`${record.id}: unknown fixable value ${page.fixable}`);
    const unknownRelated = page.related.filter((related) => related === record.id || !pageById.has(related));
    if (unknownRelated.length > 0) wrong.push(`${record.id}: related ${unknownRelated.join(', ')}`);
    return wrong;
  });
  assert.deepEqual(mismatches, []);
});

// SARIF helpUri and the editor's codeDescription link here, so every linked rule needs its page.
test('every rule documentation link points at an existing page', () => {
  const site = JSON.parse(fs.readFileSync(path.join(root, 'docs/docs.json'), 'utf8'));
  const navigation = new Set(
    [...JSON.stringify(site.navigation).matchAll(/"(rules\/[^"]+)"/g)].map((match) => match[1]),
  );
  const missing = ruleIds.filter((ruleId) => {
    const page = pageById.get(ruleId);
    return !page || !navigation.has(page.route) || ruleDocUrl(ruleId) !== `https://loadwise.mintlify.app/${page.route}`;
  });
  assert.deepEqual(missing, []);
  assert.equal(ruleDocUrl('unknown-rule'), undefined);
  assert.equal(ruleDocUrl('syntax-error'), undefined);
});

test('the compact README catalog links every legacy rule anchor to its absolute URL', () => {
  const catalog = readme.split('## Full Rule & Checker Reference')[1].split('</details>')[0];
  assert.ok(catalog.includes('<details>'));
  assert.ok(catalog.includes(`Explore ${ruleIds.length} rules across ${CHECKERS.length} checkers`));
  assert.ok(catalog.includes('loadwise explain --list'));
  const missingLinks = ruleIds.filter((ruleId) => {
    const page = pageById.get(ruleId);
    return (
      !page ||
      !catalog.includes(`<a id="${ruleId}"></a>[\`${ruleId}\`](${repositoryUrl}/blob/main/docs/${page.route}.md)`)
    );
  });
  assert.deepEqual(missingLinks, []);
  assert.doesNotMatch(readme, /^\| Rule \| Impact \| What it flags \|$/m);
  for (const checker of CHECKERS) {
    assert.ok(readme.includes(`https://loadwise.mintlify.app/checkers/${checker}`), checker);
  }
});

test('the README rule index is generated from the rule pages', async () => {
  const generated = await renderReadme(
    path.join(root, 'README.md'),
    readme,
    pages.map(({ page }) => page),
  );
  assert.equal(generated, readme, 'README.md rule index is stale. Run: npm run docs:rules');
});

// Older SARIF reports link to README#<rule-id>, so the index keeps one anchor per rule. syntax-error skips the
// unparsable file instead of becoming a finding, so it has none.
test('every rule id has exactly one README anchor', () => {
  const anchorCount = (ruleId: string) => readme.split(`<a id="${ruleId}"></a>`).length - 1;
  assert.deepEqual(
    ruleIds.filter((ruleId) => anchorCount(ruleId) !== 1),
    [],
  );
});

test('selected rule examples are current and preserve the editor language and review guidance', async () => {
  const generated = await renderRuleExamples(root, pages);
  for (const [file, { source, text }] of generated) {
    assert.equal(source, text, file);
  }
  const markdownFor = (route: string): string => {
    const rendered = generated.get(`docs/rules/${route}.md`)?.text.replaceAll('\r\n', '\n');
    assert.ok(rendered, route);
    return rendered.split('## Example from the editor\n')[1].split('## Configuration\n')[0];
  };
  const membership = markdownFor('performance/array-repeated-membership');
  assert.ok(membership.includes('```typescript'));
  assert.ok(membership.includes('new Set(allowedIds)'));
  assert.ok(!membership.includes('### Flagged example'));
  const swallowed = markdownFor('reliability/swallowed-error');
  assert.ok(swallowed.includes('### Flagged example'));
  assert.ok(swallowed.includes('### Possible rewrite'));
  assert.ok(swallowed.includes('throw new OrderNotSavedError'));
  const image = markdownFor('accessibility/a11y-img-missing-alt');
  assert.ok(image.includes('```html'));
  assert.ok(image.includes('alt='));
  assert.ok(markdownFor('performance/python-copy-growing-list').includes('```python'));
  assert.ok(markdownFor('performance/typeorm-transaction-in-loop').includes('rollback behavior can be preserved'));
});

test('rule example writes retain authored formatting and refuse edits saved after rendering', async (context) => {
  const originals = await renderRuleExamples(root, pages);
  const rulePath = 'docs/rules/performance/array-repeated-membership.md';
  const authored = [
    '## Authored notes',
    '',
    '-   Deliberate formatting.',
    '',
    '```text',
    'This rule is hidden by default in my custom config.',
    '```',
    '',
    'This rule is shown by default in the example above.',
    '',
    '',
  ].join('\r\n');
  const files = Object.fromEntries([...originals].map(([file, { source }]) => [file, source]));
  files['.prettierrc.json'] = fs.readFileSync(path.join(root, '.prettierrc.json'), 'utf8');
  files[rulePath] = files[rulePath]
    .replaceAll('\r\n', '\n')
    .replaceAll('\n', '\r\n')
    .replace('## Example from the editor', authored + '## Example from the editor')
    .replace('new Set(allowedIds)', 'stale example');
  const project = tempProject(context, files);
  const snapshot = readPages(project);
  const filename = path.join(project, rulePath);
  const concurrent = files[rulePath].replace('Deliberate formatting.', 'An edit saved during generation.');
  fs.writeFileSync(filename, concurrent);
  const rendered = await renderRuleExamples(project, snapshot);
  const selected = rendered.get(rulePath);
  assert.ok(selected);
  assert.equal(selected.source, files[rulePath]);
  assert.equal(selected.text, selected.source.replace('stale example', 'new Set(allowedIds)'));
  assert.throws(() => writeRuleDoc(filename, selected), /Rule page changed during generation/);
  assert.equal(fs.readFileSync(filename, 'utf8'), concurrent);
  const retry = (await renderRuleExamples(project, readPages(project))).get(rulePath);
  assert.ok(retry);
  writeRuleDoc(filename, retry);
  assert.equal(fs.readFileSync(filename, 'utf8'), concurrent.replace('stale example', 'new Set(allowedIds)'));
});

// A later docs site reads these pages as MDX, where a bare < or { starts markup or an expression.
test('rule pages have no bare < or { outside code', () => {
  const bareMarkup = pages
    .filter(({ page }) => {
      const prose = page.body
        .replaceAll(/```[\s\S]*?```/g, '')
        .replaceAll(/`[^`\n]*`/g, '')
        .replaceAll(/\\[<{]/g, '');
      return /[<{]/.test(prose);
    })
    .map(({ file }) => `${RULE_DOCS_DIR}/${file}`);
  assert.deepEqual(bareMarkup, []);
});

const README_DEMO_STEPS = [
  'cli-workflow-1-check.png',
  'cli-workflow-2-preview.png',
  'cli-workflow-3-apply.png',
  'cli-workflow-4-html-report.png',
];

test('the README demo shows each step image from the repository through a public URL', () => {
  const assetsUrl = 'https://raw.githubusercontent.com/loadwise-dev/loadwise/refs/heads/main/docs/assets/';
  README_DEMO_STEPS.forEach((image, index) => {
    const altPrefix = `![Step ${index + 1} of ${README_DEMO_STEPS.length}: `;
    const embed = readme.split('\n').find((line) => line.endsWith(`](${assetsUrl}${image})`));
    assert.ok(embed?.startsWith(altPrefix), `README should embed ${image} with alt text starting "${altPrefix}"`);
    assert.ok(fs.existsSync(path.join(root, 'docs/assets', image)), `docs/assets/${image} should exist`);
  });
});

test('npm pack ships examples/*.ts and no implementation .ts or .cts source files', () => {
  const pack = runNpm(['pack', '--dry-run', '--json', '--ignore-scripts'], root);
  assert.equal(pack.status, 0, pack.stderr || 'npm pack --dry-run --json failed');
  const parsed: { files?: { path: string }[] }[] = JSON.parse(pack.stdout);
  const packedPaths = (parsed[0]?.files ?? []).map((entry) => entry.path);
  assert.ok(packedPaths.length > 0, 'npm pack reported no files');
  assert.ok(packedPaths.includes('README.md'), 'npm pack should include the README');
  for (const image of ['cli-workflow.gif', ...README_DEMO_STEPS]) {
    assert.ok(!packedPaths.includes(`docs/assets/${image}`), 'npm pack should omit the remotely hosted demo images');
  }
  assert.ok(packedPaths.includes('examples/slow.ts'), 'npm pack should include examples/slow.ts');
  assert.ok(packedPaths.includes('examples/indexed.ts'), 'npm pack should include examples/indexed.ts');
  for (const guidePath of [
    'README.md',
    'findings/tsconfig.json',
    'findings/source.ts',
    'findings/avatar.html',
    'clean/tsconfig.json',
    'clean/source.ts',
    'clean/avatar.html',
    'labels.py',
    'labels-clean.py',
  ]) {
    assert.ok(packedPaths.includes(`examples/${guidePath}`), `npm pack should include examples/${guidePath}`);
  }
  assert.ok(packedPaths.includes('agent/hooks/check-edited-file.mjs'), 'npm pack should include the edit hook');
  for (const template of [
    'sublime/plugin.py',
    'zed/extension.toml',
    'zed/Cargo.toml',
    'zed/LICENSE',
    'zed/src/lib.rs',
  ]) {
    assert.ok(packedPaths.includes(`integrations/${template}`), `npm pack should include ${template}`);
  }
  const ctsSources = packedPaths.filter((filePath) => filePath.endsWith('.cts'));
  assert.deepEqual(ctsSources, [], `npm pack should not include .cts sources: ${ctsSources.join(', ')}`);
  const implTsSources = packedPaths.filter(
    (filePath) => filePath.endsWith('.ts') && !filePath.endsWith('.d.ts') && !filePath.startsWith('examples/'),
  );
  assert.deepEqual(implTsSources, [], `npm pack should not include .ts sources: ${implTsSources.join(', ')}`);
  const devOutput = packedPaths.filter(
    (filePath) => /^dist\/(?:test|scripts|bench|sentry)\//.test(filePath) || /^dist\/.*\.map$/.test(filePath),
  );
  assert.deepEqual(devOutput, [], `npm pack should not include development output: ${devOutput.join(', ')}`);
});

test('the command and agent guides cover review, reporting, and direct checker memory', () => {
  const commands = fs.readFileSync(path.join(root, 'docs/commands.mdx'), 'utf8');
  const agents = fs.readFileSync(path.join(root, 'docs/ai-agents.mdx'), 'utf8');
  const memoryParagraph = commands.split(/\r?\n/).find((line) => line.startsWith('**Memory.**'));
  assert.ok(memoryParagraph, 'missing the command guide memory paragraph');
  assert.deepEqual(
    [...memoryParagraph.matchAll(/`loadwise ([a-z0-9]+)`/g)].map((match) => match[1]),
    [...checkerSubcommands.keys()],
  );
  assert.ok(commands.includes('`loadwise check --review`'));
  assert.ok(commands.includes('`npx loadwise --report-crashes check`'));
  assert.ok(commands.includes('SECURITY.md#scope'));
  assert.ok(agents.includes('npx loadwise agent prompt --pr --report-fp'));
  assert.ok(agents.includes('`npx loadwise report-fp --rule <rule-id>`'));
});

test('the documentation describes the release in package.json', () => {
  const { problems } = releaseDocs(root, false);
  assert.deepEqual(problems, [], problems.join('\n'));
});

test('both contributing pages give the same release steps', () => {
  const releaseSteps = (file: string): string =>
    fs
      .readFileSync(path.join(root, file), 'utf8')
      .replaceAll('\r\n', '\n')
      .split('## Releasing (maintainers)')[1]
      .split('## Developer Certificate of Origin')[0]
      // The two pages link to the same places through different paths.
      .replaceAll(/\]\([^)]*\)/g, ']');
  assert.equal(releaseSteps('docs/contributing.mdx'), releaseSteps('CONTRIBUTING.md'));
});
