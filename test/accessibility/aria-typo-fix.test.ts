import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { jsxDocument } from '../../lib/accessibility/jsx-elements.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { attachSiteFixes, loadBuilders } from '../../lib/performance/site-fix.js';
import { tempProject } from '../shared/temp-project.js';

const rule = 'a11y-invalid-aria';
const filename = 'App.tsx';

function findingsFor(file: string, source: string) {
  const parsed = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  return checkMarkup(jsxDocument(parsed, file)).filter(({ ruleId }) => ruleId === rule);
}

function preview(context: TestContext, source: string) {
  const file = path.join(tempProject(context, { [filename]: source }), filename);
  const findings = findingsFor(file, source);
  assert.ok(findings.length > 0, source);
  attachSiteFixes(findings, { comments: false });
  return findings;
}

test('a reviewable ARIA typo edit renames only the quoted JSX attribute', async (context) => {
  assert.ok(await loadBuilders());
  const source = "const view = <div\r\n  title='Label' aria-lable = 'Name'\r\n/>;\r\n";
  const [finding] = preview(context, source);
  assert.ok(finding.fix?.requiresReview);
  assert.deepEqual(finding.fix.changes, [
    {
      file: finding.file,
      line: 2,
      before: "  title='Label' aria-lable = 'Name'",
      after: "  title='Label' aria-label = 'Name'",
    },
  ]);
  const fixed = source.replace(finding.fix.changes[0].before, finding.fix.changes[0].after);
  assert.deepEqual(findingsFor(filename, fixed), []);
});

test('ARIA name edits preserve JSX expressions and boolean shorthand for review', async (context) => {
  assert.ok(await loadBuilders());
  for (const value of ['={true}', '={hidden}', '']) {
    const source = `const view = <div aria-hiden${value} />;`;
    const [finding] = preview(context, source);
    assert.ok(finding.fix?.requiresReview);
    assert.equal(finding.fix.changes[0].after, source.replace('aria-hiden', 'aria-hidden'));
  }
});

test('ambiguous or competing ARIA typos stay manual', async (context) => {
  assert.ok(await loadBuilders());
  for (const source of [
    '<div aria-banana="Name" />',
    '<div aria-lavel="Name" />',
    '<div aria-lable={name} aria-label="Existing" />',
    '<div aria-lable {...props} />',
    '<div aria-lable="Name" {...props} />',
    '<div {...props} aria-lable="Name" />',
    '<div aria-lable="Name" aria-label="Existing" />',
    '<div ARIA-LABEL="Existing" aria-lable="Name" />',
    '<div aria-lable="One" aria-lable="Two" />',
    '<div aria-lable="One" aria-labl="Two" />',
  ]) {
    assert.ok(
      preview(context, `const view = ${source};\n`).every(({ fix }) => fix === undefined),
      source,
    );
  }
});

test('a reviewable ARIA role typo edits only a single quoted JSX role', async (context) => {
  assert.ok(await loadBuilders());
  const source = "export const action = <div\r\n  title='Run' role = 'Buton'\r\n/>;\r\n";
  const [finding] = preview(context, source);
  assert.ok(finding.fix?.requiresReview);
  assert.deepEqual(finding.fix.changes, [
    {
      file: finding.file,
      line: 2,
      before: "  title='Run' role = 'Buton'",
      after: "  title='Run' role = 'button'",
    },
  ]);
  const fixed = source.replace(finding.fix.changes[0].before, finding.fix.changes[0].after);
  assert.deepEqual(findingsFor(filename, fixed), []);
});

test('ARIA role typos stay manual when the edit might change role fallbacks or override another attribute', async (context) => {
  assert.ok(await loadBuilders());
  for (const source of [
    '<div role="tabe" />',
    '<div role="nav" />',
    '<div role="text" />',
    '<div role="buton dailog" />',
    '<div role={"buton"} />',
    '<div role="buton" {...props} />',
    '<div {...props} role="buton" />',
    '<div role="buton" role="main" />',
    '<div ROLE="main" role="buton" />',
  ]) {
    assert.ok(
      preview(context, `const view = ${source};\n`).every(({ fix }) => fix === undefined),
      source,
    );
  }
});
