import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { createRuleContext, withProgram } from '../helpers.js';
import { checkFrontendFile } from '../../../lib/performance/frontend/frontend-perf.js';
import { isPerfMarkupFile } from '../../../lib/accessibility/frontend-detect.js';
import { isFixedList } from '../../../lib/performance/frontend/list-identity.js';
import { scanEditorMarkup, scanPerfMarkup } from '../../../lib/performance/frontend/perf-markup.js';
import { analyzeTemplateFile } from '../../../lib/accessibility/template-file.js';
import type { Node } from 'typescript';
import type { ProgramAdapter } from '../../../lib/shared/types.js';

function ruleFindings(file: string, text: string, ruleId: string) {
  return scanPerfMarkup(file, text).findings.filter((finding) => finding.ruleId === ruleId);
}

function lines(file: string, text: string, ruleId: string): number[] {
  return ruleFindings(file, text, ruleId).map((finding) => finding.line ?? 0);
}

test('shared editor markup returns the same findings as each checker separately', () => {
  for (const [file, text] of [
    ['List.vue', '<template><img v-for="item in rows" src="photo.png" /></template>'],
    ['List.svelte', '{#each rows as row}<input value={row.title} />{/each}<img src="photo.png" />'],
    ['index.html', '<head><script src="main.js"></script></head><body><img src="photo.png"></body>'],
  ]) {
    const accessibility = analyzeTemplateFile(file, text).findings;
    const performance = scanPerfMarkup(file, text).findings;
    assert.ok(accessibility.length && performance.length, file);
    assert.deepEqual(scanEditorMarkup(file, text).findings, [...accessibility, ...performance], file);
  }
});

test('svelte-each-missing-key reports unkeyed blocks whose rows hold form controls, bindings or transitions', () => {
  const text = [
    '<script>',
    "  import Field from './Field.svelte';",
    '  let { todos } = $props();',
    '</script>',
    '{#each todos as todo}',
    '  <Field bind:value={todo.title} />',
    '{/each}',
    '<ul>',
    '  {#each todos.filter((todo) => todo.open as boolean) as { id, title }, i}',
    '    <li><input value={title} /></li>',
    '  {/each}',
    '</ul>',
    '{#each todos as todo}',
    '  <p transition:fade={{ duration: 200 }}>{todo.title}</p>',
    '{/each}',
    '{#each todos as todo}<p contenteditable bind:textContent={todo.title}></p>{/each}',
    "{#each todos ?? ' as ' as todo}<input value={todo} />{/each}",
  ].join('\n');
  assert.deepEqual(lines('List.svelte', text, 'svelte-each-missing-key'), [5, 9, 13, 16, 17]);
  const [finding] = ruleFindings('List.svelte', text, 'svelte-each-missing-key');
  assert.equal(finding.column, 1);
  assert.match(finding.message, /\(item\.id\)/);
});

test('svelte-each-missing-key ignores keyed blocks, presentational rows, fixed lists and the else branch', () => {
  const text = [
    '{#each todos as todo (todo.id)}<input bind:value={todo.title} />{/each}',
    '{#each todos as todo}<li class:done={todo.done}>{todo.title}</li>{/each}',
    '{#each todos as todo}<TodoCard {todo} />{/each}',
    '{#each todos as todo}<div bind:clientWidth={width} bind:this={rows[0]}>{todo.title}</div>{/each}',
    "{#each ['a', 'b'] as tab}<input name={tab} />{/each}",
    '{#each { length: 3 } as _, i}<input />{/each}',
    '{#each todos as todo}<li>{todo.title}</li>{:else}<input />{/each}',
    '{#each todos}<input />{/each}',
    '{#each todos as todo extra}<input />{/each}',
    '<script>const t = `{#each items as item}<input />{/each}`;</script>',
  ].join('\n');
  assert.deepEqual(ruleFindings('List.svelte', text, 'svelte-each-missing-key'), []);
});

test('svelte-index-as-key reports a block keyed by its own index only', () => {
  const text = [
    '{#each todos as todo, i (i)}<input value={todo.title} />{/each}',
    '{#each todos as todo, i (todo.id)}<input value={todo.title} />{/each}',
    '{#each todos as todo, i (i)}<li>{todo.title}</li>{/each}',
    '{#each urls as _, i (i)}<input bind:value={urls[i]} />{/each}',
  ].join('\n');
  assert.deepEqual(lines('List.svelte', text, 'svelte-index-as-key'), [1]);
  assert.deepEqual(ruleFindings('List.svelte', text, 'svelte-each-missing-key'), []);
});

test('Svelte list rows count native controls and actual directives', () => {
  const text = [
    '{#each rows as row}<Input label={row.name} />{/each}',
    '{#each rows as row}<p title=transition:fade>{row.name}</p>{/each}',
    '{#each rows as row}<p title=prefix-{row.name} transition:fade>{row.name}</p>{/each}',
    '{#each rows as row}<input value={row.name} />{/each}',
  ].join('\n');
  assert.deepEqual(lines('List.svelte', text, 'svelte-each-missing-key'), [3, 4]);
});

test('vue-index-as-key reports an index key on a row holding form input, a model binding or a transition', () => {
  const text = [
    '<template>',
    '  <TodoField v-for="(todo, index) in todos" :key="index" v-model="todo.title" />',
    '  <li v-for="(todo, i) in todos" v-bind:key="i"><input :value="todo.title" /></li>',
    '  <div v-for="(value, name, position) in settings" :key="position"><Field v-model:value="value" /></div>',
    '  <transition-group><li v-for="(todo, idx) in todos" :key="idx">{{ todo.title }}</li></transition-group>',
    '</template>',
  ].join('\n');
  assert.deepEqual(lines('List.vue', text, 'vue-index-as-key'), [2, 3, 4, 5]);
});

test('vue-index-as-key ignores object keys, presentational rows, stable keys, ranges and unused items', () => {
  const text = [
    '<template>',
    '  <Field v-for="(value, key) in settings" :key="key" v-model="settings[key]" />',
    '  <TodoCard v-for="(todo, index) in todos" :key="index" :todo="todo" />',
    '  <TodoField v-for="(todo, index) in todos" :key="todo.id" v-model="todo.title" />',
    '  <input v-for="(n, index) in 5" :key="index" />',
    '  <input v-for="(tab, index) in [\'a\', \'b\']" :key="index" />',
    '  <input v-for="(_, index) in urls" :key="index" v-model="urls[index]" />',
    '  <Tabs v-for="(example, index) in examples" :key="index" v-model="openTabs[ index ]" />',
    '  <li v-for="(todo, index) in todos" :key="index"><input type="checkbox" v-model="checked[index]" /></li>',
    '  <template v-for="(todo, index) in todos" :key="index"><input v-model="todo.title" /></template>',
    '</template>',
  ].join('\n');
  assert.deepEqual(ruleFindings('List.vue', text, 'vue-index-as-key'), []);
});

test('Vue models rooted in the row retain item state when a child property uses the index', () => {
  const text = [
    '<template>',
    '<Editor v-for="(todo, index) in todos" :key="index" v-model="todo.fields[index]" />',
    '<input v-for="(todo, index) in todos" :key="index" v-model="(todo).fields[index]" />',
    '<input v-for="(todo, index) in todos" :key="index" v-model="open[index]" />',
    '</template>',
  ].join('\n');
  assert.deepEqual(lines('List.vue', text, 'vue-index-as-key'), [2, 3]);
});

test('vue-index-as-key exempts numeric setup constants only where template bindings do not shadow them', () => {
  const text = [
    '<script setup lang="ts">',
    'const count: number = 5;',
    'const mutableRows = getRows();',
    '</script>',
    '<template>',
    '  <input v-for="(n, index) in count" :key="index" />',
    '  <template v-for="count in groups">',
    '    <input v-for="(row, index) in count" :key="index" />',
    '  </template>',
    '  <Rows v-slot="{ count }">',
    '    <input v-for="(row, index) in count" :key="index" />',
    '  </Rows>',
    '  <input v-for="(row, index) in mutableRows" :key="index" />',
    '  <input v-for="(count, index) in count" :key="index" />',
    '</template>',
  ].join('\n');
  assert.deepEqual(lines('List.vue', text, 'vue-index-as-key'), [8, 11, 13]);
});

test('Vue object keys, presentational components and literal directives do not imply stateful position keys', () => {
  const text = [
    '<template>',
    '  <input v-for="(row, index) in { first, second }" :key="index" />',
    '  <input v-for="(row, index) in ({ first, second })" :key="index" />',
    '  <input v-for="(row, key, index) in { first, second }" :key="index" />',
    '  <input v-for="(row, index) in [first, second]" :key="index" />',
    '  <Input v-for="(row, index) in rows" :key="index" />',
    '  <div v-for="(row, index) in rows" :key="index"><span v-pre v-model="row.title" /></div>',
    '  <div v-for="(row, index) in rows" :key="index"><div v-pre><transition /></div></div>',
    '  <div v-for="(row, index) in rows" :key="index"><input v-pre v-model="positions[index]" /></div>',
    '  <div v-for="(row, index) in rows" :key="index"><Field v-model="row.title" /></div>',
    '  <input v-for="(row, index) in rows" :key="index" v-bind="{ key: row.id }" />',
    '  <input v-for="(row, index) in rows" :key="index" :[dynamicKey]="row.id" />',
    '  <input v-for="(row, index) in rows" v-bind="{ key: row.id }" :key="index" />',
    '</template>',
  ].join('\n');
  assert.deepEqual(lines('List.vue', text, 'vue-index-as-key'), [4, 5, 9, 10, 13]);
});

test('frontend-render-blocking-script distinguishes script-only documents and local playgrounds from app shells', () => {
  const contextual = (html: string) =>
    ruleFindings('index.html', html, 'frontend-render-blocking-script').map((finding) =>
      Boolean(finding.contextualReason),
    );
  const script = '<script src="bootstrap.js"></script>';
  const head = '<html><head>' + script + '</head>';
  assert.deepEqual(contextual('<!DOCTYPE html>' + head + '</html>'), [true]);
  assert.deepEqual(contextual(head + '</html>'), [false]);
  assert.deepEqual(contextual('<!doctype html>' + head + 'Welcome</html>'), [false]);
  assert.deepEqual(contextual('<!doctype html>' + head + '<body><div id="root"></div></body></html>'), [false]);
  const scripts = '<script src="./playground/init.ts"></script>' + script;
  assert.deepEqual(contextual('<html><head><title>SDK Playground</title>' + scripts + '</head></html>'), [true, false]);
  assert.deepEqual(contextual('<html><head><title>SDK</title>' + scripts + '</head></html>'), [false, false]);
});

test('frontend-render-blocking-script reads HTML shells and svelte:head', () => {
  const shell = [
    '<!doctype html>',
    '<html>',
    '  <head>',
    '    <script src="https://cdn.example.test/analytics.js"></script>',
    '    <script src="/legacy.js" type="text/javascript"></script>',
    '    <script type="module" src="/src/main.ts"></script>',
    '    <script src="/a.js" defer></script>',
    '    <script src="/b.js" async></script>',
    '    <script src="/c.js" nomodule></script>',
    '    <script type="application/ld+json" src="/data.json"></script>',
    '    <script>window.theme = localStorage.theme;</script>',
    '    <noscript><script src="/never.js"></script></noscript>',
    '    <script src="/old.js" type="text/ecmascript"></script>',
    '    <script src="/empty.js" type=""></script>',
    '    <script src="/blank.js" type="   "></script>',
    '    <script src="/padded.js" type=" text/javascript "></script>',
    '    <script src="/nbsp.js" type="\u00a0text/javascript"></script>',
    '    <script src="/data.js" type="text/javascript; charset=utf-8"></script>',
    '  </head>',
    '  <body><script src="/tail.js"></script></body>',
    '</html>',
  ].join('\n');
  assert.deepEqual(lines('index.html', shell, 'frontend-render-blocking-script'), [4, 5, 13, 14, 16]);
  const svelte = [
    '<svelte:head>',
    '  <script src="https://widgets.example.test/w.js"></script>',
    '  <script src="https://widgets.example.test/x.js" defer></script>',
    '  <script src={widgetUrl} async={false}></script>',
    '  <script src={null}></script>',
    '  <script src="{ undefined }"></script>',
    '  <script src={widgetUrl}></script>',
    '  <script src={""}></script>',
    "  <script src={''}></script>",
    '  <script src={``}></script>',
    '  <script src={newUrl}></script>',
    '</svelte:head>',
    '<script src="/not-head.js"></script>',
  ].join('\n');
  assert.deepEqual(lines('Page.svelte', svelte, 'frontend-render-blocking-script'), [2, 4, 7, 11]);
  const impliedBody =
    '<html><head><script src="/early.js"></script><title>T</title><div>Ready</div><script src="/tail.js"></script></html>';
  assert.deepEqual(lines('index.html', impliedBody, 'frontend-render-blocking-script'), [1]);
});

test('frontend-render-blocking-script stops at the body after an omitted head closing tag', () => {
  const source = [
    '<html>',
    '<head><title>Example</title>',
    '<script src="/head.js"></script><body>',
    '<script src="/body.js"></script>',
    '</body></html>',
  ].join('\n');
  assert.deepEqual(lines('index.html', source, 'frontend-render-blocking-script'), [3]);
});

test('frontend-render-blocking-script accounts for language only when type is absent', () => {
  const html = [
    '<html><head>',
    '  <script src="/vbs.js" language="vbscript"></script>',
    '  <script src="/js.js" language="JavaScript"></script>',
    '  <script src="/js12.js" language="javascript1.2"></script>',
    '  <script src="/empty-lang.js" language=""></script>',
    '  <script src="/type-wins.js" type="text/javascript" language="vbscript"></script>',
    '  <script src="/empty-type-wins.js" type="" language="vbscript"></script>',
    '  <script src="/json-wins.js" type="application/ld+json" language="javascript"></script>',
    '</head></html>',
  ].join('\n');
  assert.deepEqual(lines('index.html', html, 'frontend-render-blocking-script'), [3, 4, 5, 6, 7]);
  const svelte = ['<svelte:head>', '  <script src="/dyn-lang.js" language={lang}></script>', '</svelte:head>'].join(
    '\n',
  );
  assert.deepEqual(lines('Page.svelte', svelte, 'frontend-render-blocking-script'), []);
});

test('the perf markup pass reads Vue and Svelte components and HTML app shells only', () => {
  assert.equal(isPerfMarkupFile('src/App.vue'), true);
  assert.equal(isPerfMarkupFile('src/routes/+page.svelte'), true);
  assert.equal(isPerfMarkupFile('index.html'), true);
  assert.equal(isPerfMarkupFile('src/app.html'), true);
  assert.equal(isPerfMarkupFile('templates/app.html'), false);
  assert.equal(isPerfMarkupFile('src/app/orders.component.html'), false);
});

function angularFindings(template: string): string[] {
  const source = `import { Component } from '@angular/core';
@Component({ selector: 'x', template: ${JSON.stringify(template)} })
export class X { todos: { id: string; title: string }[] = []; }`;
  return withProgram(
    'export {};',
    {
      'node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
      'x.ts': source,
    },
    (program: ProgramAdapter) => {
      const sourceFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('x.ts'));
      assert.ok(sourceFile);
      const reported: string[] = [];
      const context = createRuleContext(program, {
        report(_node: Node, ruleId: string, message: string) {
          if (ruleId === 'angular-track-by-index') reported.push(message);
        },
      });
      checkFrontendFile(sourceFile, context);
      return reported;
    },
    { experimentalDecorators: true, lib: ['lib.es2022.d.ts'], jsx: ts.JsxEmit.Preserve },
  );
}

test('angular-track-by-index reports @for blocks tracked by $index whose rows hold form state or animations', () => {
  for (const template of [
    '@for (todo of todos(); track $index) { <app-field [(ngModel)]="todo.title" /> }',
    '@for (todo of todos; let i = $index; track i) { <li><input [value]="todo.title"></li> }',
    '@for (todo of todos; track $index) { <li [@fade]>{{ todo.title }}</li> }',
  ]) {
    const found = angularFindings(template);
    assert.equal(found.length, 1, template);
    assert.match(found[0], /track item\.id/);
  }
  const two = angularFindings(
    "@for (a of todos; track $index) { <input> } @for (b of todos; track $index) { <p>Don't</p><select></select> }",
  );
  assert.equal(two.length, 1);
  assert.match(two[0], /and 1 more/);
});

test('angular-track-by-index ignores stable tracking, fixed lists, presentational rows and comments', () => {
  for (const template of [
    '@for (todo of todos; track todo.id) { <input [value]="todo.title"> }',
    "@for (tab of ['a', 'b']; track $index) { <input [name]=\"tab\"> }",
    '@for (todo of todos; track $index) { <app-todo-card [todo]="todo" /> }',
    '<!-- @for (todo of todos; track $index) { <input> } -->',
    '@for (_ of slots(); track $index) { <input> }',
    '@for (todo of todos; track $index) { <ng-container>{{ todo.title }}</ng-container> }',
    '@for (todo of todos; track $index) { <input-preview [todo]="todo" /> }',
    '@for (todo of todos; track $index) { <p>Read about formControlName</p> }',
    '@for (todo of todos; track $index) { <p title="formControlName">{{ todo.title }}</p> }',
    "@for (todo of todos; track $index) { {{ '<input>' }} }",
    '<p title="@for (todo of todos; track $index) { <input> }">Example</p>',
    "{{ '@for (todo of todos; track $index) { <input> }' }}",
    "@if (show) { @for (todo of todos; track $index) { {{ '{' }} } <input> }",
    '@if (show) { @for (todo of todos; track $index) { <span [title]="\'{\'" /> } <input> }',
  ])
    assert.deepEqual(angularFindings(template), [], template);
});

test('angular-track-by-index keeps native controls inside a block with quoted delimiters', () => {
  const template = "@for (todo of todos; track $index) { <span [title]=\"'}'\">Don't</span>{{ '}' }}<input/> }";
  assert.equal(angularFindings(template).length, 1);
});

test('angular-track-by-index associates nested stateful controls with the containing loops', () => {
  const template =
    '@for (group of groups; track $index) { @if (group.open) { @for (row of group.rows; track $index) { <app-field [formControl]="row.control" /> } } }';
  const found = angularFindings(template);
  assert.equal(found.length, 1);
  assert.match(found[0], /@for \(group of groups; track \$index\).*and 1 more/);
});

test('fixed literal lists handle spacing, embedded commas and trailing commas', () => {
  for (const list of ['[]', '[   ]', `["first, second", 'third', -1.25, true, false, ]`, '5'])
    assert.equal(isFixedList(list), true, list);
  for (const list of ['[,]', '[1,,]', '[true, enabled]', '[...items]', '[[1], [2]]', '[item.title]'])
    assert.equal(isFixedList(list), false, list);
});

test('fixed boolean arrays have stable positional rows', () => {
  const rule = 'svelte-each-missing-key';
  assert.equal(
    ruleFindings('Flags.svelte', '{#each [true, false] as flag}<input checked={flag} />{/each}', rule).length,
    0,
  );
  assert.equal(ruleFindings('Flags.svelte', '{#each flags as flag}<input checked={flag} />{/each}', rule).length, 1);
});

test('Svelte nested list state reaches its ancestor loops without crossing a sibling boundary', () => {
  const source = [
    '{#each groups as group}',
    '{#each group.rows as row}<input value={row.name} />{/each}',
    '{#each group.labels as label}<p>{label}</p>{/each}',
    '{/each}',
    '{#each tags as tag}<p>{tag}</p>{/each}',
  ].join('\n');
  assert.deepEqual(lines('Page.svelte', source, 'svelte-each-missing-key'), [1, 2]);
});

test('Svelte false script flags are absent from rendered head tags', () => {
  const source = [
    '<svelte:head>',
    '<script src="/reader-a.js" async={false}></script>',
    '<script src="/reader-b.js" defer={false}></script>',
    '<script src="/reader-c.js" nomodule={false}></script>',
    '<script src="/reader-d.js" async={true}></script>',
    '<script src="/reader-e.js" defer></script>',
    '</svelte:head>',
  ].join('\n');
  assert.deepEqual(lines('Flags.svelte', source, 'frontend-render-blocking-script'), [2, 3, 4]);
  assert.deepEqual(
    lines(
      'index.html',
      '<head><script src="/reader.js" async="false"></script></head>',
      'frontend-render-blocking-script',
    ),
    [],
  );
});
