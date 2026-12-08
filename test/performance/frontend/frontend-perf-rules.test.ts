// Frontend rules added by the frontend performance pass, plus the Next.js waterfall scope that grew to layouts and
// the Pages Router: each test pairs the reported shape with the look-alikes that must stay quiet.
import assert from 'node:assert/strict';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { scanVueTracking } from '../../../lib/performance/frontend/template-tracking.js';
import { tempProject } from '../../shared/temp-project.js';

const analyze =
  process.env.PERF_CHECK_TEST_NATIVE === '1'
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;

const config = JSON.stringify({
  compilerOptions: {
    target: 'ES2022',
    lib: ['ES2022', 'DOM', 'DOM.Iterable'],
    jsx: 'preserve',
    experimentalDecorators: true,
    types: [],
  },
  include: ['**/*.ts', '**/*.tsx'],
});
const reactStub = {
  'node_modules/react/package.json': '{"name":"react","types":"index.d.ts"}',
  'node_modules/react/index.d.ts': 'export declare function useCallback<T>(callback: T, deps: unknown[]): T;',
};
const angularStub = {
  'node_modules/@angular/core/package.json': '{"name":"@angular/core","types":"index.d.ts"}',
  'node_modules/@angular/core/index.d.ts': 'export declare function Component(metadata: object): ClassDecorator;',
};

function linesOf(context: TestContext, ruleId: string, files: Record<string, string>): string[] {
  const root = tempProject(context, { 'tsconfig.json': config, ...files });
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  return output.findings
    .filter((finding) => finding.ruleId === ruleId)
    .map(({ file, line }) => `${path.relative(root, file ?? '').replaceAll('\\', '/')}:${line}`)
    .sort();
}

test('next-server-fetch-waterfall checks App Router layouts and Pages Router data functions', (context) => {
  const independent = `  const first = await (await fetch('https://api.example.test/a')).json();
  const second = await (await fetch('https://api.example.test/b')).json();`;
  const dependent = `  const first = await (await fetch('https://api.example.test/a')).json();
  const second = await (await fetch(\`https://api.example.test/b/\${first.id}\`)).json();`;
  const found = linesOf(context, 'next-server-fetch-waterfall', {
    'package.json': '{"dependencies":{"next":"*"}}',
    'app/layout.tsx': `export default async function Layout({ children }: { children: unknown }) {\n${independent}\n  return children;\n}`,
    'pages/orders.tsx': `export async function getServerSideProps() {\n${independent}\n  return { props: {} };\n}\nexport default function Orders() { return null; }`,
    'pages/catalog.tsx': `export const getStaticProps = async () => {\n${independent}\n  return { props: {} };\n};\nexport default function Catalog() { return null; }`,
    'pages/profile.tsx': `export async function getServerSideProps() {\n${dependent}\n  return { props: {} };\n}`,
    // Not a data function Next runs before rendering, and not a route file.
    'pages/helpers.tsx': `async function load() {\n${independent}\n}\nexport default function Helpers() { return null; }`,
    'pages/api/report.ts': `export async function getServerSideProps() {\n${independent}\n}`,
    'components/widget.tsx': `export default async function Widget() {\n${independent}\n  return null;\n}`,
  });
  assert.deepEqual(found, ['app/layout.tsx:3', 'pages/catalog.tsx:3', 'pages/orders.tsx:3']);
});

test('frontend-render-blocking-script reports classic head scripts only', (context) => {
  const found = linesOf(context, 'frontend-render-blocking-script', {
    'app/layout.tsx': `import Head from 'next/head';
export default function Layout() {
  return (
    <html>
      <head>
        <script src="https://cdn.example.test/a.js"></script>
        <script async src="https://cdn.example.test/b.js"></script>
        <script defer={true} src="https://cdn.example.test/c.js"></script>
        <script async={false} src="https://cdn.example.test/d.js"></script>
        <script type="module" src="/e.js"></script>
        <script type="text/javascript" src="/f.js"></script>
        <script dangerouslySetInnerHTML={{ __html: 'window.x = 1' }} />
        {process.env.TAG ? <script src={process.env.TAG}></script> : null}
      </head>
      <body>
        <script src="https://cdn.example.test/g.js"></script>
        <Head><script src="https://cdn.example.test/h.js" /></Head>
      </body>
    </html>
  );
}`,
  });
  assert.deepEqual(found, [
    'app/layout.tsx:11',
    'app/layout.tsx:13',
    'app/layout.tsx:17',
    'app/layout.tsx:6',
    'app/layout.tsx:9',
  ]);
});

test('react-unthrottled-input-fetch reports direct fetches from text field change handlers', (context) => {
  const found = linesOf(context, 'react-unthrottled-input-fetch', {
    ...reactStub,
    'search.tsx': `import { useCallback } from 'react';
declare function debounced(value: string): void;
export function Search() {
  function onType(event: { target: { value: string } }) { void fetch('/api/q?' + event.target.value); }
  const onNotes = useCallback((event: { target: { value: string } }) => fetch('/api/n', { method: 'POST', body: event.target.value }), []);
  const fetchLater = (value: string) => setTimeout(() => fetch('/api/q?' + value), 300);
  return (
    <form>
      <input onChange={(event) => fetch('/api/q?' + event.target.value)} />
      <input type="email" onInput={onType} />
      <textarea onChange={onNotes} />
      <input onChange={(event) => debounced(event.target.value)} />
      <input onChange={(event) => fetchLater(event.target.value)} />
      <input type="checkbox" onChange={() => fetch('/api/toggle')} />
      <input type={'radio'} onChange={() => fetch('/api/pick')} />
      <input onFocus={() => fetch('/api/warm')} />
      <Field onChange={() => fetch('/api/q')} />
    </form>
  );
}
function Field(props: { onChange: () => void }) { return <input onChange={props.onChange} />; }`,
  });
  assert.deepEqual(found, ['search.tsx:10', 'search.tsx:11', 'search.tsx:9']);
});

test('react-unthrottled-input-fetch reports React Native TextInput change handlers', (context) => {
  const found = linesOf(context, 'react-unthrottled-input-fetch', {
    'search.tsx': `import { TextInput } from 'react-native';
import * as RN from 'react-native';
declare const props: object;
export function Search() {
  return (
    <>
      <TextInput onChangeText={(text) => fetch('/api/q?' + text)} />
      <RN.TextInput onChange={() => fetch('/api/q')} />
      <TextInput onSubmitEditing={() => fetch('/api/q')} />
      <TextInput onChangeText={(text) => setTimeout(() => fetch('/api/q?' + text), 300)} />
      <TextInput {...props} onChangeText={(text) => fetch('/api/q?' + text)} />
    </>
  );
}`,
    'local.tsx': `function TextInput(props: { onChangeText: (text: string) => void }) { return null; }
export function Search() {
  return <TextInput onChangeText={(text) => fetch('/api/q?' + text)} />;
}`,
  });
  assert.deepEqual(found, ['search.tsx:7', 'search.tsx:8']);
});

test('react-unthrottled-input-fetch ignores a shadowed fetch', (context) => {
  const found = linesOf(context, 'react-unthrottled-input-fetch', {
    'search.tsx': `export function Search({ fetch }: { fetch: (query: string) => void }) {
  return <input onChange={(event) => fetch(event.target.value)} />;
}`,
  });
  assert.deepEqual(found, []);
});

test('angular-template-method-call reports looping members bound in a template', (context) => {
  const found = linesOf(context, 'angular-template-method-call', {
    ...angularStub,
    'cart.component.ts': `import { Component } from '@angular/core';
@Component({
  selector: 'app-cart',
  template: \`{{ total() }} {{ count }} <b [title]="this.names()">{{ label('x') }}</b>
    <button (click)="save()">Save</button> <!-- {{ legacy() }} -->
    @if (expensive().length) { <i>{{ wrapped() }}</i> }
    <li *ngFor="let row of rows">{{ row.total() }}</li>\`,
})
export class CartComponent {
  rows: { total(): number; price: number }[] = [];
  total() { return this.rows.reduce((sum, row) => sum + row.price, 0); }
  get count() { let n = 0; for (const row of this.rows) n += row.price; return n; }
  names() { return this.rows.map((row) => String(row.price)).join(','); }
  label(text: string) { return text.split('').join(''); }
  save() { return this.rows.filter((row) => row.price > 0); }
  legacy() { return this.rows.some((row) => row.price > 0); }
  expensive() { return [...this.rows].sort((left, right) => left.price - right.price); }
  wrapped() { return this.total() * 2; }
  unused() { return this.rows.find((row) => row.price > 0); }
}`,
  });
  assert.deepEqual(found, [
    'cart.component.ts:11',
    'cart.component.ts:12',
    'cart.component.ts:13',
    'cart.component.ts:17',
    'cart.component.ts:18',
  ]);
});

test('vue-v-if-with-v-for reports a v-if that reads the loop variable on the v-for element', () => {
  const source = `<template>
  <li v-for="order in orders" v-if="order.paid" :key="order.id"></li>
  <li v-for="({ id }, index) in rows" :key="id" v-if="index > 0"></li>
  <li v-for="order in orders" v-if="visible" :key="order.id"></li>
  <li v-for="order in orders" v-if="mode === 'order'" :key="order.id"></li>
  <li v-for="order in orders" v-show="order.paid" :key="order.id"></li>
  <li v-for="{ id: key } in rows" v-if="id" :key="key"></li>
  <template v-for="order in orders" :key="order.id"><li v-if="order.paid"></li></template>
  <div v-pre><li v-for="order in orders" v-if="order.paid"></li></div>
</template>`;
  const lines = scanVueTracking('Orders.vue', source)
    .findings.filter((finding) => finding.ruleId === 'vue-v-if-with-v-for')
    .map(({ line, column }) => `${line}:${column}`);
  assert.deepEqual(lines, ['2:31', '3:49']);
});

test('angular-template-method-call ignores object-literal keys and needs an explicit OnPush', (context) => {
  const component = (name: string, changeDetection: string) => `import { Component } from '@angular/core';
declare const ChangeDetectionStrategy: { OnPush: 0; Default: 1 };
@Component({
  selector: 'app-${name}',
  template: \`<b [ngClass]="{ active: isOn, total: big }">{{ count }}</b>\`,
  ${changeDetection}
})
export class ${name}Component {
  rows: number[] = [];
  isOn = true;
  big = false;
  get active() { return this.rows.some((row) => row > 0); }
  get total() { return this.rows.reduce((sum, row) => sum + row, 0); }
  get count() { return this.rows.filter((row) => row > 0).length; }
}`;
  const root = tempProject(context, {
    'tsconfig.json': config,
    ...angularStub,
    'default.component.ts': component('Default', 'changeDetection: ChangeDetectionStrategy.Default,'),
    'push.component.ts': component('Push', 'changeDetection: ChangeDetectionStrategy.OnPush,'),
  });
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  const found = output.findings
    .filter((finding) => finding.ruleId === 'angular-template-method-call')
    .map((finding) => `${path.basename(finding.file ?? '')}:${finding.line}:${Boolean(finding.contextualReason)}`)
    .sort();
  assert.deepEqual(found, ['default.component.ts:14:false', 'push.component.ts:14:true']);
});

test('next-server-fetch-waterfall treats only absolute or base-prefixed templates as independent URLs', (context) => {
  const page = (first: string, second: string) =>
    `const base = 'https://api.example.test';\nexport default async function Page() {\n  const first = await (await fetch(${first})).json();\n  const second = await (await fetch(${second})).json();\n  return null;\n}`;
  const found = linesOf(context, 'next-server-fetch-waterfall', {
    'package.json': '{"dependencies":{"next":"*"}}',
    'app/based/page.tsx': page('`${base}/a`', '`https://api.example.test/b?v=${1}`'),
    'app/relative/page.tsx': page('`/api/a?v=${1}`', '`/api/b?v=${2}`'),
  });
  assert.deepEqual(found, ['app/based/page.tsx:4']);
});

test('frontend-render-blocking-script leaves a computed async alone', (context) => {
  const found = linesOf(context, 'frontend-render-blocking-script', {
    'app/layout.tsx': `declare const isProd: boolean;
export default function Layout() {
  return (
    <html>
      <head>
        <script async={isProd} src="https://cdn.example.test/a.js"></script>
        <script defer={!isProd} src="https://cdn.example.test/b.js"></script>
      </head>
    </html>
  );
}`,
  });
  assert.deepEqual(found, []);
});

test('frontend-render-blocking-script skips noModule scripts and scripts without a URL', (context) => {
  const found = linesOf(context, 'frontend-render-blocking-script', {
    'app/layout.tsx': `export default function Layout() {
  return (
    <html>
      <head>
        <script noModule src="/legacy-polyfills.js"></script>
        <script src={null}></script>
        <script src={undefined}></script>
        <script src=""></script>
        <script src="/still-blocking.js"></script>
      </head>
    </html>
  );
}`,
  });
  assert.deepEqual(found, ['app/layout.tsx:9']);
});

test('angular-template-method-call ignores loops inside callbacks the member only defines', (context) => {
  const found = linesOf(context, 'angular-template-method-call', {
    ...angularStub,
    'rows.component.ts': `import { Component } from '@angular/core';
@Component({
  selector: 'app-rows',
  template: \`<app-table [sorter]="sorter()" [onPick]="picker()" [summary]="summary()"></app-table>\`,
})
export class RowsComponent {
  rows: { price: number }[] = [];
  sorter() { return (items: { price: number }[]) => items.sort((left, right) => left.price - right.price); }
  picker() { return () => { for (const row of this.rows) console.log(row); }; }
  helper() { return this.rows.filter((row) => row.price > 0); }
  summary() { return () => this.helper(); }
}`,
  });
  assert.deepEqual(found, []);
});

test('vue-v-if-with-v-for ignores destructuring defaults and callback parameters that shadow the alias', () => {
  const source = `<template>
  <li v-for="({ id: rowId = fallback }) in rows" v-if="fallback" :key="rowId"></li>
  <li v-for="item in items" v-if="otherItems.some(item => item.active)" :key="item.id"></li>
  <li v-for="item in items" v-if="otherItems.some((item, index) => index > 0)" :key="item.id"></li>
  <li v-for="item in items" v-if="otherItems.some(other => other.id === item.id)" :key="item.id"></li>
  <li v-for="item in items" v-if="otherItems.some(item => item.active) && item.visible" :key="item.id"></li>
</template>`;
  const lines = scanVueTracking('Rows.vue', source)
    .findings.filter((finding) => finding.ruleId === 'vue-v-if-with-v-for')
    .map(({ line }) => line);
  assert.deepEqual(lines, [5, 6]);
});

test('react-unthrottled-input-fetch skips a handler with a time-based rate limit', (context) => {
  const found = linesOf(context, 'react-unthrottled-input-fetch', {
    'search.tsx': `export function Search() {
  const last = { current: 0 };
  return (
    <form>
      <input onChange={(event) => { const now = Date.now(); if (now - last.current < 300) return; last.current = now; void fetch('/api/q?' + event.target.value); }} />
      <input onChange={(event) => { if (event.timeStamp - last.current < 300) return; void fetch('/api/q'); }} />
      <input onChange={(event) => { if (!event.target.value) return; void fetch('/api/q?' + event.target.value); }} />
    </form>
  );
}`,
  });
  assert.deepEqual(found, ['search.tsx:7']);
});

test('angular-template-method-call counts only members that run: getter reads, method calls, not pipe names', (context) => {
  const found = linesOf(context, 'angular-template-method-call', {
    ...angularStub,
    'prices.component.ts': `import { Component } from '@angular/core';
@Component({
  selector: 'app-prices',
  template: \`<app-button [action]="action"></app-button> {{ amount | currency }} {{ amount | number: digits }}
    {{ fallback || subtotal }} {{ wrapped }}\`,
})
export class PricesComponent {
  rows: { price: number }[] = [];
  amount = 0;
  calculate() { return this.rows.reduce((sum, row) => sum + row.price, 0); }
  get action() { return this.calculate; }
  get currency() { return this.rows.map((row) => row.price).join(','); }
  get digits() { return this.rows.filter((row) => row.price > 0).length; }
  fallback = 0;
  get subtotal() { return this.rows.some((row) => row.price > 0) ? 1 : 0; }
  get wrapped() { return this.calculate() * 2; }
}`,
  });
  assert.deepEqual(found, ['prices.component.ts:13', 'prices.component.ts:15', 'prices.component.ts:16']);
});

test('vue-v-if-with-v-for ignores object keys named like the alias but keeps shorthand reads', () => {
  const source = `<template>
  <li v-for="item in items" v-if="accept({ item: true })" :key="item.id"></li>
  <li v-for="item in items" v-if="accept({ id: 1, item: true })" :key="item.id"></li>
  <li v-for="item in items" v-if="accept({ item })" :key="item.id"></li>
  <li v-for="item in items" v-if="ready ? item : null" :key="item.id"></li>
</template>`;
  const lines = scanVueTracking('Items.vue', source)
    .findings.filter((finding) => finding.ruleId === 'vue-v-if-with-v-for')
    .map(({ line }) => line);
  assert.deepEqual(lines, [4, 5]);
});
