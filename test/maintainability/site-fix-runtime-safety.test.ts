import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { collectEdges } from '../../lib/maintainability/architecture/architecture.js';
import { buildFix, createFileCache } from '../../lib/maintainability/cli/site-fix.js';
import { nestingEdits } from '../../lib/maintainability/site-fixes/if-rewrites.js';
import { tempProject } from '../shared/temp-project.js';

test('JSX factories keep their runtime edge and cannot become type-only imports', (context) => {
  const file = 'view.tsx';
  const specifier = "'./factory'";
  const cases: [string, Record<string, string>, string][] = [
    ['React', { jsx: 'react' }, ''],
    ['React', { jsx: 'react-native' }, ''],
    ['React', { jsx: 'preserve' }, ''],
    ['h', { jsx: 'react' }, '/* @jsx h */'],
    ['Fragment', { jsx: 'react' }, '/* @jsxFrag Fragment */'],
    ['Fragment', { jsx: 'react', jsxFactory: 'h', jsxFragmentFactory: 'Fragment' }, ''],
  ];
  for (const [name, compilerOptions, pragma] of cases) {
    const declaration = `import ${name} from ${specifier};`;
    const source = [pragma, declaration, 'export const view = <><div /></>;'].join('\n');
    const root = tempProject(context, {
      [file]: source,
      'tsconfig.json': JSON.stringify({ compilerOptions }),
    });
    const load = createFileCache(root);
    const parsed = load(file)?.sourceFile;
    assert.ok(parsed);
    const { options } = ts.convertCompilerOptionsFromJson(compilerOptions, root);
    const edges = collectEdges(parsed, file, () => 'factory.ts', options);
    assert.equal(edges[0]?.kind, 'eager', name);
    const finding = {
      ruleId: 'dependency-cycle',
      message: 'cycle',
      file,
      line: 2,
      column: declaration.indexOf(specifier) + 1,
    };
    assert.equal(buildFix(finding, load), undefined, name);
  }
});

test('length guards check the original type before replacing truthiness with optional chaining', () => {
  function guard(type: string) {
    const source = [
      `function visit(items: string[] | ${type}) {`,
      '  if (items && items.length > 0) {',
      '    console.log(items);',
      '  }',
      '}',
    ].join('\n');
    const parsed = ts.createSourceFile('visit.ts', source, ts.ScriptTarget.Latest, true);
    const [declaration] = parsed.statements;
    assert.ok(ts.isFunctionDeclaration(declaration) && declaration.body);
    const [statement] = declaration.body.statements;
    assert.ok(ts.isIfStatement(statement));
    const [edit] = nestingEdits(statement.thenStatement, parsed);
    assert.ok(edit);
    return edit.text;
  }
  assert.match(guard('undefined'), /items\?\.length/);
  assert.doesNotMatch(guard('false'), /items\?\.length/);
});

test('custom JSX factory edges follow deferred rendering and skip unused fragment factories', () => {
  const file = 'view.tsx';
  const source = [
    "import React from './react';",
    "import h from './element';",
    "import Fragment from './fragment';",
    'export const render = () => <div />;',
  ].join('\n');
  const parsed = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const edges = collectEdges(parsed, file, (specifier) => specifier, {
    jsx: ts.JsxEmit.React,
    jsxFactory: 'h',
    jsxFragmentFactory: 'Fragment',
  });
  assert.deepEqual(
    edges.map(({ to, kind }) => [to, kind]),
    [['./element', 'deferred']],
  );
});

test('JSX factory edges resolve each implicit use in its lexical scope', () => {
  const file = 'view.tsx';
  const source = [
    "import h from './element';",
    "import Fragment from './fragment';",
    "{ const Fragment = 'section'; console.log(<></>); function h() {} }",
    'export const render = (h: Function) => <></>;',
  ].join('\n');
  const parsed = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  const edges = collectEdges(parsed, file, (specifier) => specifier, {
    jsx: ts.JsxEmit.React,
    jsxFactory: 'h',
    jsxFragmentFactory: 'Fragment',
  });
  assert.deepEqual(
    edges.map(({ to, kind }) => [to, kind]),
    [['./fragment', 'deferred']],
  );
});

test('the site-fix cache refuses UTF-16 files with incompatible byte offsets', (context) => {
  const root = tempProject(context);
  fs.writeFileSync(path.join(root, 'legacy.ts'), '\uFEFFexport const value = 1;', 'utf16le');
  assert.equal(createFileCache(root)('legacy.ts'), null);
});
