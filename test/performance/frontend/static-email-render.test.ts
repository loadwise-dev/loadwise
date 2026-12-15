import assert from 'node:assert/strict';
import path from 'node:path';
import { test } from 'node:test';
import ts from 'typescript';
import { tempProject } from '../../shared/temp-project.js';
import { analyzeSources } from '../../../lib/performance/projects.js';
import { createRuleContext, withProgram } from '../helpers.js';
import { checkFrontendFile } from '../../../lib/performance/frontend/frontend-perf.js';

const template = `export const ReceiptEmail = () => {
  const Item = () => <li/>;
  return <Item/>;
};`;
const renderer = `
  import * as views from './templates';
  export async function render(key: keyof typeof views, props: unknown) {
    const View = views[key];
    const server = (await import('react-dom/server')).default;
    return server.renderToStaticMarkup(View(props));
  }`;

function reason(render = renderer, consumer = '', view = template, verbatimModuleSyntax = false) {
  return withProgram(
    'export {};',
    {
      'templates/ReceiptEmail.tsx': view,
      'templates/index.ts': "export { ReceiptEmail } from './ReceiptEmail';",
      'render.ts': render,
      'other.tsx': consumer,
    },
    (program) => {
      const file = program.getSourceFiles?.().find((source) => source.fileName.endsWith('ReceiptEmail.tsx'));
      assert.ok(file);
      const results: (string | undefined)[] = [];
      checkFrontendFile(
        file,
        createRuleContext(program, {
          report(node, rule, _message, contextual) {
            if (rule !== 'react-component-defined-in-component') return;
            assert.equal(file.getLineAndCharacterOfPosition(node.getStart()).line + 1, 2);
            results.push(contextual);
          },
        }),
      );
      assert.equal(results.length, 1);
      return results[0];
    },
    {
      jsx: ts.JsxEmit.Preserve,
      module: ts.ModuleKind.ESNext,
      moduleResolution: ts.ModuleResolutionKind.Bundler,
      verbatimModuleSyntax,
    },
  );
}

test('keeps a nested email component contextual when its registry feeds static markup', () => {
  assert.match(reason() ?? '', /renderToStaticMarkup/);
  const generic = renderer.replace('render(key: keyof typeof views', 'render<K extends keyof typeof views>(key: K');
  assert.match(reason(generic) ?? '', /renderToStaticMarkup/);
});

test('erased references to a static email and its registry do not count as runtime consumers', () => {
  const typedTemplate = template + 'type Email = typeof ReceiptEmail;';
  const typedRenderer = renderer.replace('return server', 'type Output = typeof View; return server');
  assert.match(reason(renderer, '', typedTemplate) ?? '', /renderToStaticMarkup/);
  assert.match(reason(typedRenderer) ?? '', /renderToStaticMarkup/);
  assert.match(reason(renderer + 'type Email = typeof views.ReceiptEmail;') ?? '', /renderToStaticMarkup/);
  assert.equal(reason(renderer, '', typedTemplate + 'const preview = typeof ReceiptEmail;'), undefined);
});

test('keeps the warning if another module can access the registry or an exported preview', () => {
  assert.equal(reason(renderer + 'export { views as preview };'), undefined);
  assert.equal(reason(renderer + 'export { views };'), undefined);
  assert.equal(reason(renderer, '', template + 'export { ReceiptEmail as Preview };'), undefined);
});

test('only ignores erased type-only consumers of the registry', () => {
  for (const consumer of [
    "import { type ReceiptEmail } from './templates';",
    "export { type ReceiptEmail } from './templates';",
  ]) {
    assert.ok(reason(renderer, consumer));
    assert.equal(reason(renderer, consumer, template, true), undefined);
  }
  assert.equal(reason(renderer, "import './templates';"), undefined);
  assert.equal(
    reason(renderer, "import { type ReceiptEmail, ReceiptEmail as Preview } from './templates';"),
    undefined,
  );
});

test('a preview in another project keeps exactly one actionable warning in either scan order', (context) => {
  const config = (files: string[]) =>
    JSON.stringify({
      compilerOptions: { jsx: 'preserve', types: [], moduleResolution: 'bundler', module: 'esnext' },
      files,
    });
  const root = tempProject(context, {
    'templates/ReceiptEmail.tsx': template,
    'templates/index.ts': "export { ReceiptEmail } from './ReceiptEmail';",
    'render.ts': renderer,
    'preview.tsx': "import { ReceiptEmail } from './templates'; export const Preview = () => <ReceiptEmail/>;",
    'static.json': config(['render.ts', 'templates/index.ts', 'templates/ReceiptEmail.tsx']),
    'preview.json': config(['preview.tsx']),
    'shared.json': config(['render.ts']),
    'overlap.json': config(['preview.tsx', 'templates/ReceiptEmail.tsx']),
  });
  const scan = (...names: string[]) =>
    analyzeSources({ project: names.map((name) => path.join(root, name)), files: [] })
      .findings.filter((f) => f.ruleId === 'react-component-defined-in-component')
      .map((f) => !!f.contextualReason);
  assert.deepEqual(scan('static.json'), [true]);
  assert.deepEqual(scan('static.json', 'shared.json'), [true]);
  for (const name of ['preview.json', 'overlap.json']) {
    assert.deepEqual(scan('static.json', name), [false]);
    assert.deepEqual(scan(name, 'static.json'), [false]);
  }
});

test('keeps nested components actionable for other renderers, escaping templates and mixed consumers', () => {
  for (const source of [
    '',
    "'use client';" + renderer,
    renderer.replace('keyof typeof views', '"Other"'),
    renderer.replace('react-dom/server', './server'),
    renderer.replace('renderToStaticMarkup', 'renderToString'),
    renderer.replace('View(props)', 'other(props)'),
    renderer.replace('const View', 'let View'),
    renderer.replace('return server', 'preview(View); return server'),
    renderer.replace('return server', 'preview(views); return server'),
    renderer.replace('views[key]', 'views["OtherEmail"]'),
  ])
    assert.equal(reason(source), undefined, source);
  for (const consumer of [
    "import { ReceiptEmail as View } from './templates'; export const Preview = () => <View/>;",
    "import * as views from './templates/ReceiptEmail'; export const Preview = () => <views.ReceiptEmail/>;",
    "export const preview = require('./templates/ReceiptEmail');",
    "export const preview = module.require('./templates');",
    "import registry = require('./templates'); export const preview = registry;",
    'export const preview = (path: string) => import(path);',
    "export * from './templates';",
    "export const preview = () => import('./templates');",
  ])
    assert.equal(reason(renderer, consumer), undefined, consumer);
  assert.equal(reason(renderer, '', "'use client';" + template), undefined);
});
