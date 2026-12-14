import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../../shared/temp-project.js';

const analyze =
  process.env.PERF_CHECK_TEST_NATIVE === '1'
    ? (await import('../../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../../lib/performance/projects.js')).analyzeSources;
const config = JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, include: ['**/*.tsx'] });

test('reports independent GETs in known Next Server Component pages', (context) => {
  const waterfall = `
    export default async function Page() {
      const products = await fetch('https://example.test/products');
      const reviews = await fetch('https://example.test/reviews', { method: 'GET' });
      return [products, reviews];
    }
  `;
  const files = {
    'tsconfig.json': config,
    'package.json': '{"dependencies":{"next":"*"}}',
    'app/products/page.tsx': waterfall,
    'globals.tsx': ' '.repeat(100) + 'declare const sharedHeaders: Record<string, string>;',
    'app/headers/page.tsx': waterfall.replace("method: 'GET'", 'headers: sharedHeaders'),
    'app/client/page.tsx': "'use client';\n" + waterfall,
    'app/dependent/page.tsx': waterfall.replace("'https://example.test/reviews'", 'products.url'),
    'app/duplicate/page.tsx': waterfall.replace("'https://example.test/reviews'", "'https://example.test/products'"),
    'app/writes/page.tsx': waterfall.replace("'GET'", "'POST'"),
    'app/products/component.tsx': waterfall,
    'app/shadowed/page.tsx': 'const fetch = async (_url: string, options?: RequestInit) => options;\n' + waterfall,
    'app/side-effect/page.tsx': waterfall.replace('const reviews', 'console.log(products); const reviews'),
    'app/computed-binding/page.tsx':
      'declare function audit(): "status";\n' + waterfall.replace('const products', 'const { [audit()]: products }'),
    'app/binding-default/page.tsx':
      'declare function audit(): number;\n' +
      waterfall.replace('const products', 'const { status: products = audit() }'),
  };
  const root = tempProject(context, files);
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  const matching = output.findings.filter(({ ruleId }) => ruleId === 'next-server-fetch-waterfall');
  assert.deepEqual(
    matching.map(({ file, line, column }) => [path.relative(root, file ?? '').replaceAll('\\', '/'), line, column]),
    [
      ['app/headers/page.tsx', 4, 29],
      ['app/products/page.tsx', 4, 29],
    ],
  );
  assert.ok(matching.every(({ contextualReason, fix }) => contextualReason && !fix));
  const unrelatedRoot = tempProject(context, {
    'tsconfig.json': config,
    'package.json': '{}',
    'app/products/page.tsx': waterfall,
  });
  const unrelated = analyze({ project: path.join(unrelatedRoot, 'tsconfig.json'), files: [] });
  assert.ok('findings' in unrelated);
  assert.equal(unrelated.findings.filter(({ ruleId }) => ruleId === 'next-server-fetch-waterfall').length, 0);
});

test('reports independent GETs in default-exported async arrow and function declaration pages', (context) => {
  const body = `{
      const products = await fetch('https://example.test/products');
      const reviews = await fetch('https://example.test/reviews');
      return [products, reviews];
    }`;
  const helper = `async function load() ${body}`;
  const files = {
    'tsconfig.json': config,
    'package.json': '{"dependencies":{"next":"*"}}',
    'app/inline/page.tsx': `export default async () => ${body};`,
    'app/named/page.tsx': `const Page = async () => ${body};\nexport default Page;`,
    'app/declared/page.tsx': `async function Page() ${body}\nexport default Page;`,
    'app/declared-sync/page.tsx': `${helper}\nfunction Page() { return load(); }\nexport default Page;`,
    'app/client/page.tsx': `'use client';\nexport default async () => ${body};`,
    'app/not-default/page.tsx': `export const Page = async () => ${body};\nexport default function Fallback() { return null; }`,
    'app/sync-arrow/page.tsx': `${helper}\nconst Page = () => load();\nexport default Page;`,
    'app/reassignable/page.tsx': `let Page = async () => ${body};\nexport default Page;`,
  };
  const root = tempProject(context, files);
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  assert.deepEqual(
    output.findings
      .filter(({ ruleId }) => ruleId === 'next-server-fetch-waterfall')
      .map(({ file, line }) => [path.relative(root, file ?? '').replaceAll('\\', '/'), line])
      .sort(),
    [
      ['app/declared/page.tsx', 3],
      ['app/inline/page.tsx', 3],
      ['app/named/page.tsx', 3],
    ],
  );
});
