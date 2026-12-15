import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../lib/accessibility/analyze.js';
import { isNextAppRoute } from '../../lib/accessibility/frame-child-packages.js';
import { discoverFrameCallers } from '../../lib/accessibility/frame-spread-callers.js';
import languageFixes from '../../lib/accessibility/site-fixes/html-language.js';
import autoplayFixes from '../../lib/accessibility/site-fixes/media-autoplay.js';
import { bindingNames, svelteScopeNames, vueScopeNames } from '../../lib/accessibility/template-binding-scope.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import { withProgram } from '../performance/helpers.js';
import { tempProject } from '../shared/temp-project.js';
import { checkTemplateFile } from './check-template-file.js';

test('Next route detection accepts a linked checkout but rejects a non-route', (context) => {
  const directory = tempProject(context, {
    'project/package.json': JSON.stringify({ dependencies: { next: '15' } }),
    'project/app/page.tsx': '',
    'project/app/layout.tsx': '',
  });
  const linked = path.join(directory, 'linked');
  fs.symlinkSync(path.join(directory, 'project'), linked, process.platform === 'win32' ? 'junction' : 'dir');
  assert.equal(isNextAppRoute(path.join(linked, 'app/page.tsx')), true);
  assert.equal(isNextAppRoute(path.join(linked, 'app/layout.tsx')), false);
});

test('relative HTML findings resolve sibling components using the loaded file location', (context) => {
  const directory = tempProject(context, {
    'card.ts': '@Component({templateUrl: "./card.html"}) class Card {}',
  });
  const filename = 'card.html';
  for (const [builder, text] of [
    [languageFixes['a11y-html-missing-lang'], '<html xml:lang="en"><body>Welcome</body></html>'],
    [autoplayFixes['a11y-media-autoplay'], '<audio src="song.ogg" controls autoplay></audio>'],
  ] as const) {
    const [finding] = checkTemplateFile(filename, text);
    assert.ok(finding);
    const load = () => ({ filename, absolute: path.join(directory, filename), text, lineStarts: [0] });
    assert.ok(builder({ finding, text, load: () => null }));
    assert.equal(builder({ finding, text, load }), undefined);
  }
});

test('Svelte runtime scopes exclude type names and include parameters after generic annotations', () => {
  assert.deepEqual(svelteScopeNames('each', 'items) as item'), ['item']);
  assert.deepEqual(bindingNames('value: Item = fallback'), ['value']);
  assert.deepEqual(svelteScopeNames('each', 'items as item: Map<string, Value>, index (item.id)'), ['item', 'index']);
  assert.deepEqual(svelteScopeNames('snippet', 'panel<T extends Item>(item: T, {id}: Row)'), ['item', 'id']);
  const source = '<script lang="ts" generics="T extends Row"></script>{#each items as item: T}<a/>{/each}';
  const { roots } = templateDocument('Card.svelte', source, 'svelte');
  assert.deepEqual([...(roots.at(-1)?.scopedNames ?? [])], ['item']);
});

test('HTML unquoted values retain the final slash and Angular visibility bindings stay dynamic', () => {
  const html = templateDocument('index.html', '<a href=/docs/>Docs</a>', 'html');
  assert.deepEqual(html.roots[0].attributes[0].value, { kind: 'static', text: '/docs/' });
  const angular = templateDocument('panel.component.html', '<div [style.visibility]="mode"></div>', 'angular');
  assert.equal(angular.roots[0].attributes[0].name, 'style');
  assert.equal(angular.roots[0].attributes[0].value.kind, 'dynamic');
});

test('inline Angular findings and their same-document references use the source filename', () => {
  const source = [
    "import { Component } from '@angular/core';",
    '@Component({ template: `<button><a href="/">Go</a></button>` }) class Panel {}',
  ].join('\n');
  const findings = withProgram(source, {}, (program, file) => analyzeFile(program, file));
  const nested = findings.find(({ related }) => Array.isArray(related));
  assert.ok(nested && Array.isArray(nested.related));
  assert.equal(nested.related[0].file, nested.file);
});

test('Vue v-for splits compact bindings and ignores delimiters inside defaults', () => {
  assert.deepEqual(vueScopeNames('v-for', '(item,i)in items'), ['item', 'i']);
  assert.deepEqual(vueScopeNames('v-for', "(item = 'a in b', i) in items"), ['item', 'i']);
  assert.deepEqual(vueScopeNames('v-for', "({value = 'a of b', other}, i) of items"), ['value', 'other', 'i']);
});

test('quoted and wrapped static Angular template values keep original source locations', () => {
  const source = [
    "import { Component } from '@angular/core';",
    "@Component({ 'template': ('<img>' as const) }) class Card {}",
    '@Component({ template: (`<img>`) }) class Panel {}',
    '@Component({ template: (`<img>${dynamic}`) }) class Dynamic {}',
  ].join('\n');
  const findings = withProgram(source, {}, (program, file) => analyzeFile(program, file));
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [2, 3].map((line) => [line, source.split('\n')[line - 1].indexOf('<img>') + 1]),
  );
});

test('frame callers and embedded viewport context resolve directory imports', (context) => {
  const moduleName = process.platform === 'win32' ? './FRAME' : './frame';
  const directory = tempProject(context, {
    'Page.tsx': `import Frame from '${moduleName}'; export const view = <Frame head={<meta name="viewport" content="maximum-scale=1" />} />;`,
    'frame/index.tsx':
      "import {createPortal} from 'react-dom'; export default function Frame({head}) {return <iframe>{createPortal(head, ref.contentDocument.head)}</iframe>}",
  });
  const page = path.join(directory, 'Page.tsx');
  const options = {
    jsx: ts.JsxEmit.Preserve,
    module: ts.ModuleKind.ESNext,
    moduleResolution: ts.ModuleResolutionKind.Bundler,
    noLib: true,
    types: [],
  };
  const program = ts.createProgram([page], options, ts.createCompilerHost(options, true));
  const source = program.getSourceFile(page);
  const frame = program.getSourceFile(path.join(directory, 'frame/index.tsx'));
  assert.ok(source && frame);
  const declaration = frame.statements.find(ts.isFunctionDeclaration);
  assert.ok(declaration);
  assert.equal(discoverFrameCallers(program, declaration).length, 1);
  const viewport = analyzeFile(program, source).find(({ ruleId }) => ruleId === 'a11y-viewport-zoom-disabled');
  assert.ok(viewport?.contextualReason);
});
