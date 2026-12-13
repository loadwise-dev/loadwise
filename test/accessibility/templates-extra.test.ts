// Markup-file behaviour around the parser limits, the per-folder caches, generated folders and review comments.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { hasFrontendSources } from '../../lib/accessibility/frontend-detect.js';
import { scanMarkupFiles } from '../../lib/accessibility/markup-files.js';
import type { MarkupElement } from '../../lib/accessibility/markup.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { checkTemplateFile } from './check-template-file.js';
import { tempDirectory } from '../shared/temp-project.js';

const missingAltRuleId = 'a11y-img-missing-alt';
const maxExpectedDepth = 502;

function createDirectory(context: TestContext): string {
  return tempDirectory(context, 'loadwise-a11y-extra-');
}

function missingAltLines(file: string, text: string): (number | undefined)[] {
  return checkTemplateFile(file, text)
    .filter((finding) => finding.ruleId === missingAltRuleId)
    .map((finding) => finding.line);
}

function nestingDepth(elements: readonly MarkupElement[]): number {
  let depth = 0;
  for (let level = elements; level.length; level = level[level.length - 1].children) depth++;
  return depth;
}

test('loadwise-reviewed comments dismiss markup findings on the line above or the same line', () => {
  const above = '<!-- loadwise-reviewed a11y-img-missing-alt -- decorative sprite -->\n<img src="a">';
  const sameLine = '<img src="a"> <!-- loadwise-reviewed a11y-img-missing-alt -- decorative sprite -->';
  for (const text of [above, sameLine]) {
    const finding = checkTemplateFile('page.html', text).find((candidate) => candidate.ruleId === missingAltRuleId);
    assert.equal(finding?.contextualReason, 'Reviewed in source: decorative sprite');
  }
  const otherRule = '<!-- loadwise-reviewed a11y-button-name -- not this one -->\n<img src="a">';
  const unrelated = checkTemplateFile('page.html', otherRule).find(
    (candidate) => candidate.ruleId === missingAltRuleId,
  );
  assert.ok(unrelated);
  assert.equal(unrelated.contextualReason, undefined);
  const vue =
    '<template>\n  <!-- loadwise-reviewed a11y-img-missing-alt -- decorative -->\n  <img src="a">\n</template>';
  assert.equal(checkTemplateFile('Sample.vue', vue)[0]?.contextualReason, 'Reviewed in source: decorative');
});

test('a "do not edit" note in page text after a comment does not mark the page as generated', () => {
  const handWritten = ['<!-- header -->', '<p>Please do not edit this --> sample</p>', '<img src="a">'].join('\n');
  assert.deepEqual(missingAltLines('page.html', handWritten), [3]);
  assert.deepEqual(missingAltLines('page.html', '<!-- do not edit -->\n<img src="a">'), []);
});

test('thousands of unclosed elements parse with bounded nesting', () => {
  const document = templateDocument('deep.html', '<div>'.repeat(10_000) + '<img src="a">', 'html');
  assert.ok(nestingDepth(document.roots) <= maxExpectedDepth);
  assert.doesNotThrow(() => checkMarkup(document));
});

test('unmatched braces and interpolation openers parse in linear time', () => {
  assertLinearTime((scale) => templateDocument('Many.svelte', '<p>' + '{ '.repeat(100_000 * scale) + '</p>', 'svelte'));
  assertLinearTime((scale) => templateDocument('many.html', '<p>' + '{{ x '.repeat(100_000 * scale) + '</p>', 'html'));
});

test('unclosed Angular block conditions parse in linear time', () => {
  const unclosedBlocks = (scale: number) => '<img src="a.png">' + '@if(\n'.repeat(8_000 * scale);
  const parse = (scale: number) => templateDocument('many.component.html', unclosedBlocks(scale), 'angular');
  assert.deepEqual(
    parse(1).roots.map((element) => element.tagName),
    ['img'],
  );
  assertLinearTime(parse);
});

test('sibling templateUrl metadata is read once per scan and refreshed between scans', (context) => {
  const directory = createDirectory(context);
  const scriptPath = path.join(directory, 'card.ts');
  const files = ['card.html', 'panel.html'].map((name) => path.join(directory, name));
  for (const file of files) fs.writeFileSync(file, '<img style="display:none" src="a.png">');
  const component = (styles: string) => `@Component({ templateUrl: './card.html', ${styles} }) class Card {}
    @Component({ templateUrl: './panel.html', styles: [] }) class Panel {}`;
  fs.writeFileSync(scriptPath, component('styles: []'));
  const open = context.mock.method(fs, 'openSync');
  const scan = () => scanMarkupFiles({ roots: [], explicitFiles: files });
  assert.deepEqual(scan().findings, []);
  assert.equal(open.mock.calls.filter(({ arguments: args }) => args[0] === fs.realpathSync(scriptPath)).length, 1);
  fs.writeFileSync(scriptPath, component("styleUrl: './card.css'"));
  assert.deepEqual(
    scan().findings.map(({ ruleId }) => ruleId),
    [missingAltRuleId],
  );
  fs.writeFileSync(scriptPath, component('...metadata'));
  assert.deepEqual(
    scan().findings.map(({ ruleId }) => ruleId),
    [missingAltRuleId],
  );
  fs.writeFileSync(
    scriptPath,
    component("...{ selector: 'card' }") +
      "@Component({templateUrl: './nested/card.html', styles: ['img { display:block }']}) class Nested {}",
  );
  assert.deepEqual(scan().findings, []);
  fs.writeFileSync(scriptPath, component("styles: ['  ']"));
  assert.deepEqual(scan().findings, []);
});

test('a bounded sibling scan keeps uncertain Angular style overrides local to component templates', (context) => {
  const directory = createDirectory(context);
  const component = path.join(directory, 'card.component.html');
  const ordinary = path.join(directory, 'page.html');
  const markup = '<img style="display:none" src="a.png">\n<img style="display:none !important" src="b.png">';
  for (const file of [component, ordinary]) fs.writeFileSync(file, markup);
  const limit = 50;
  for (let index = 0; index < limit; index++) fs.writeFileSync(path.join(directory, `helper${index}.ts`), '');
  const scan = () => scanMarkupFiles({ roots: [], explicitFiles: [component, ordinary] });
  assert.deepEqual(scan().findings, []);
  fs.writeFileSync(path.join(directory, 'extra.ts'), '');
  const open = context.mock.method(fs, 'openSync');
  const result = scan();
  assert.equal(open.mock.calls.filter(({ arguments: args }) => String(args[0]).endsWith('.ts')).length, limit);
  assert.deepEqual(
    result.findings.map(({ file, ruleId, line }) => [path.basename(file ?? ''), ruleId, line]),
    [['card.component.html', missingAltRuleId, 1]],
  );
});

test('oversized siblings cannot supply metadata or prevent discovery of later components', (context) => {
  const directory = createDirectory(context);
  const oversized = path.join(directory, 'a.ts');
  fs.writeFileSync(oversized, "@Component({ templateUrl: './page.html', styleUrl: './other.css' }) class Other {}");
  fs.truncateSync(oversized, (1 << 20) + 1);
  fs.writeFileSync(
    path.join(directory, 'b.ts'),
    "@Component({ templateUrl: './panel.html', styleUrl: './panel.css' }) class Panel {}",
  );
  const markup = '<img style="display:none" src="a.png">';
  assert.deepEqual(missingAltLines(path.join(directory, 'page.html'), markup), []);
  assert.deepEqual(missingAltLines(path.join(directory, 'card.component.html'), markup), [1]);
  assert.deepEqual(missingAltLines(path.join(directory, 'panel.html'), markup), [1]);
});

test('generated and report folders are excluded at any depth', (context) => {
  const directory = createDirectory(context);
  const markup = '<img src="a">';
  for (const folder of ['src', 'packages/web/coverage', 'docs/_build', 'site']) {
    fs.mkdirSync(path.join(directory, folder), { recursive: true });
    fs.writeFileSync(path.join(directory, folder, 'page.html'), markup);
  }
  assert.equal(scanMarkupFiles({ roots: [directory], explicitFiles: [] }).scannedFiles, 1);
  assert.equal(hasFrontendSources(directory), true);
  const reportsOnly = createDirectory(context);
  fs.mkdirSync(path.join(reportsOnly, 'packages', 'api', 'htmlcov'), { recursive: true });
  fs.writeFileSync(path.join(reportsOnly, 'packages', 'api', 'htmlcov', 'index.html'), markup);
  assert.equal(hasFrontendSources(reportsOnly), false);
});

test('source folders that share a name with build output are scanned below the root', (context) => {
  const directory = createDirectory(context);
  for (const folder of ['apps/site', 'src/out']) {
    fs.mkdirSync(path.join(directory, folder), { recursive: true });
    fs.writeFileSync(path.join(directory, folder, 'page.html'), '<img src="a">');
  }
  assert.equal(scanMarkupFiles({ roots: [directory], explicitFiles: [] }).scannedFiles, 2);
});

test('an unreadable explicit markup file is skipped with a note instead of aborting', (context) => {
  const note = context.mock.method(console, 'error', () => undefined);
  const missing = path.join(os.tmpdir(), 'loadwise-a11y-missing-file.html');
  const result = scanMarkupFiles({ roots: [], explicitFiles: [missing] });
  assert.equal(result.scannedFiles, 0);
  assert.equal(result.skippedFiles?.length, 1);
  assert.match(String(note.mock.calls[0]?.arguments[0]), /Skipped that file/);
});
