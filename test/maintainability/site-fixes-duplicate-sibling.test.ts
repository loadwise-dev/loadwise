import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import test, { type TestContext } from 'node:test';
import ts from 'typescript';
import { applyFix } from '../../lib/editor/apply-fix.js';
import { buildFix, createFileCache } from '../../lib/maintainability/cli/site-fix.js';
import type { FixChange } from '../../lib/shared/types.js';

const helper = `// Handle an optional JSON field from a form.
function parseItems(value: unknown): unknown {
  if (value === undefined || value === null || value === '') return undefined;
  if (Array.isArray(value)) return value;
  if (typeof value === 'string') {
    try {
      const parsed: unknown = JSON.parse(value);
      return Array.isArray(parsed) ? parsed : [parsed];
    } catch {
      return value;
    }
  }
  return value;
}`;
const files = ['create.ts', 'update.ts'];
const template =
  "import { initialize } from './bootstrap';\n\n" +
  helper +
  '\n\ninitialize();\nexport const transform = (input: unknown) => parseItems(input);\n';

function fixture(context: TestContext, source = template) {
  const scratch = path.join(os.tmpdir(), 'AI-Work');
  fs.mkdirSync(scratch, { recursive: true });
  const root = fs.mkdtempSync(path.join(scratch, 'loadwise-sibling-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const sites = files.map((file) => {
    fs.writeFileSync(path.join(root, file), source);
    const line = source.split('\n').findIndex((row) => row.startsWith('function parseItems')) + 1;
    return { file, line, column: 10 };
  });
  const finding = { ...sites[0], ruleId: 'duplicate-implementation', message: 'duplicate', related: sites.slice(1) };
  return {
    root,
    build: (createdModules = new Set<string>()) => {
      const load = createFileCache(root);
      load.createdModules = createdModules;
      return buildFix(finding, load);
    },
  };
}

test('duplicate sibling modules share a closed helper without importing each other or executing another initializer', async (context) => {
  const { root, build } = fixture(context);
  const fix = build();
  assert.ok(fix);
  assert.equal(fix.requiresReview, true);
  assert.equal(fix.requiresExplicitSelection, true);
  const created = fix.changes.find((change: FixChange) => change.create);
  assert.ok(created);
  assert.equal(created.file, 'parse-items.ts');
  assert.match(created.after, /^\/\/ Handle an optional JSON field/);
  const result = applyFix(fix, {
    readFile: (file) => fs.readFileSync(path.join(root, file), 'utf8'),
    writeFile: (file, text: string) => fs.writeFileSync(path.join(root, file), text),
  });
  assert.equal(result.error, undefined);
  fs.writeFileSync(path.join(root, 'bootstrap.js'), 'exports.calls = 0; exports.initialize = () => exports.calls++;');
  for (const file of [...files, created.file]) {
    const source = fs.readFileSync(path.join(root, file), 'utf8');
    const compiled = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS } });
    fs.writeFileSync(path.join(root, file.replace('.ts', '.js')), compiled.outputText);
  }
  const bootstrap: { default: { calls: number } } = await import(pathToFileURL(path.join(root, 'bootstrap.js')).href);
  for (const [index, file] of files.entries()) {
    const { transform }: { transform: (value: unknown) => unknown } = await import(
      pathToFileURL(path.join(root, file.replace('.ts', '.js'))).href
    );
    assert.equal(bootstrap.default.calls, index + 1);
    const existing = ['a'];
    assert.equal(transform(existing), existing);
    assert.deepEqual(transform('[1,2]'), [1, 2]);
    assert.deepEqual(transform('true'), [true]);
    assert.equal(transform('unparsed'), 'unparsed');
    assert.equal(transform(''), undefined);
  }
});

test('sibling extraction refuses captures, type dependencies, escaping identity, comments with directives and collisions', (context) => {
  for (const source of [
    template.replace('return value;\n}', 'return initialize(value);\n}'),
    template.replaceAll('value: unknown', 'value: FormValue') + '\ninterface FormValue { text: string }',
    template.replace('parseItems(input);', 'parseItems;'),
    template.replace('return value;\n}', 'return parseItems;\n}'),
    template.replace('// Handle', '// @ts-ignore Handle'),
    template.replace('\n}\n\ninitialize();', '\n} /* keep this */\n\ninitialize();'),
  ]) {
    assert.equal(fixture(context, source).build(), undefined);
  }
  const { root, build } = fixture(context);
  fs.writeFileSync(path.join(root, 'parse-items.js'), 'module.exports = {};');
  assert.equal(build(), undefined);
});

test('a new sibling follows the existing filename style and retains the shared license header', (context) => {
  const header = '// SPDX-License-Identifier: MIT\n\n';
  const { root, build } = fixture(context, header + template);
  fs.writeFileSync(path.join(root, 'parseAccount.ts'), 'export {};');
  fs.writeFileSync(path.join(root, 'parseProfile.ts'), 'export {};');
  const fix = build();
  assert.ok(fix);
  const created = fix.changes.find((change: FixChange) => change.create);
  assert.equal(created?.file, 'parseItems.ts');
  assert.ok(created.after.startsWith(header));
  assert.ok(fix.changes.some((change: FixChange) => change.after?.includes("from './parseItems'")));
  assert.ok(build(new Set(['other/PARSEITEMS.ts'])));
  assert.equal(build(new Set(['PARSEITEMS.ts'])), undefined);
  fs.writeFileSync(path.join(root, 'PARSEITEMS.js'), 'export {};');
  assert.equal(build(), undefined);
});

test('sibling extraction stays manual when the source licenses disagree', (context) => {
  const { root, build } = fixture(context, '// SPDX-License-Identifier: MIT\n\n' + template);
  fs.writeFileSync(path.join(root, 'update.ts'), '// SPDX-License-Identifier: ISC\n\n' + template);
  assert.equal(build(), undefined);
});

test('a separate SPDX block still participates in deciding whether notices match', (context) => {
  const copyright = '// Copyright Example Corp.\n\n';
  const notice = copyright + '// SPDX-License-Identifier: MIT\n\n';
  const { root, build } = fixture(context, notice + template);
  const created = build()?.changes.find((change) => change.create);
  assert.ok(created?.after.startsWith(notice));
  fs.writeFileSync(path.join(root, 'update.ts'), copyright + '// SPDX-License-Identifier: ISC\n\n' + template);
  assert.equal(Boolean(build()), false);
});

test('a sibling copies the license after a shebang without carrying the compiler directive', (context) => {
  const header = '// SPDX-License-Identifier: MIT\n';
  const { build } = fixture(context, '#!/usr/bin/env node\n' + header + '// @ts-nocheck\n\n' + template);
  const created = build()?.changes.find((change) => change.create);
  assert.ok(created);
  assert.ok(created.after.startsWith(header + '\n'));
  assert.doesNotMatch(created.after, /@ts-nocheck|#!\//);
});

test('a notice sharing a block comment with a compiler directive stays manual', (context) => {
  const { build } = fixture(context, '/* SPDX-License-Identifier: MIT\n * @jsxRuntime classic\n */\n' + template);
  assert.equal(build(), undefined);
});

test('license continuation paragraphs without another marker are copied and compared', (context) => {
  const notice = '// Copyright Example Corp.\n\n// Permission is hereby granted for redistribution.\n\n';
  const { root, build } = fixture(context, notice + template);
  const created = build()?.changes.find((change) => change.create);
  assert.ok(created?.after.startsWith(notice));
  fs.writeFileSync(path.join(root, 'update.ts'), notice.replace('granted', 'withheld') + template);
  assert.equal(build(), undefined);
});

test('detached lint and formatting pragmas stay out of the generated helper', (context) => {
  const header = '// SPDX-License-Identifier: MIT\n\n';
  const continuation = '// The word eslint-disable here is part of the notice.\n\n';
  const detachedPragmas =
    [
      '/* eslint-disable no-console */',
      '// oxlint-disable-next-line no-console',
      '// prettier-ignore',
      '/** @format */',
    ].join('\n\n') + '\n\n';
  const { build } = fixture(context, header + continuation + detachedPragmas + template);
  const created = build()?.changes.find((change) => change.create);
  assert.ok(created);
  assert.ok(created.after.startsWith(header + continuation));
  assert.doesNotMatch(created.after, /eslint-disable no-console|oxlint-disable|prettier-ignore|@format/);
});

test('a continuation paragraph sharing a comment with a lint pragma stays manual', (context) => {
  const notice = '// SPDX-License-Identifier: MIT\n\n';
  const mixed = '/* eslint-disable no-console\n * Permission to redistribute is hereby granted.\n */\n\n';
  const { build } = fixture(context, notice + mixed + template);
  assert.equal(Boolean(build()), false);
});

test('inline lint rationale can contain a license condition, so extraction stays manual', (context) => {
  const header = '// Copyright Example Corp.\n\n';
  const plainPragma = '/* eslint-disable no-console */\n\n';
  const inlineNotice = '/* eslint-disable no-console -- Redistribution requires attribution. */\n\n';
  const differentNotice = inlineNotice.replace('attribution', 'written permission');
  const { root, build } = fixture(context, plainPragma + header + template);
  const created = build()?.changes.find((change) => change.create);
  assert.ok(created?.after.startsWith(header));
  for (const file of files) fs.writeFileSync(path.join(root, file), header + inlineNotice + template);
  assert.equal(Boolean(build()), false);
  fs.writeFileSync(path.join(root, 'update.ts'), header + differentNotice + template);
  assert.equal(Boolean(build()), false);
});
