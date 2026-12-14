import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import test from 'node:test';
import path from 'node:path';
import ts from 'typescript';
import { analyzeFile } from '../../lib/accessibility/analyze.js';
import type { Finding } from '../../lib/shared/types.js';

const base = {
  'Frame.tsx': [
    'export const Frame = ({ items }) => <div>',
    '{items ? items.map(item => typeof item === "object" ? <iframe {...item.frame} /> : <span key={item}/>) : null}',
    '</div>;',
  ].join('\n'),
  'Wrapper.tsx': [
    'import { Frame } from "./Frame";',
    'const Main = ({ children }) => <main>{children}</main>;',
    'export function Wrapper(props) { return <Main><Frame {...props} /></Main>; }',
  ].join('\n'),
  'View.tsx': [
    'import { Wrapper } from "./Wrapper";',
    'export default function View(props) { const { source } = props; return <Wrapper items={source.data.items as string[]} />; }',
  ].join('\n'),
  'load.ts': [
    'import { z } from "zod";',
    'const schema = z.object({ data: z.object({ items: z.array(z.union([z.string(), z.object({ frame: z.object({ src: z.string() }) })])).optional() }) });',
    'export async function load(input: unknown) { const { data } = schema.parse(input); return { source: { data } }; }',
  ].join('\n'),
  'app/catalog/page.tsx': [
    'import View from "../../View";',
    'import { load } from "../../load";',
    'export default async function Page() { const props = await load(raw); return <View {...props} />; }',
  ].join('\n'),
};

function findings(
  overrides: Record<string, string | undefined> = {},
  exposeProjectSources = true,
  next = true,
): Finding[] {
  const root = fs.mkdtempSync(path.join(fs.realpathSync.native(os.tmpdir()), 'loadwise-frame-route-'));
  try {
    fs.writeFileSync(path.join(root, 'package.json'), JSON.stringify({ dependencies: next ? { next: '15.0.0' } : {} }));
    const files = Object.entries({ ...base, ...overrides }).flatMap(([relative, content]) => {
      if (content === undefined) return [];
      const file = path.join(root, relative);
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, content);
      return [file];
    });
    const options: ts.CompilerOptions = {
      jsx: ts.JsxEmit.Preserve,
      module: ts.ModuleKind.ESNext,
      moduleResolution: ts.ModuleResolutionKind.Bundler,
      noLib: true,
      types: [],
    };
    const program = ts.createProgram(files, options, ts.createCompilerHost(options, true));
    const source = program.getSourceFile(path.join(root, 'Frame.tsx'));
    assert.ok(source);
    const analyzerProgram = exposeProjectSources
      ? program
      : {
          getCompilerOptions: () => program.getCompilerOptions(),
          getTypeChecker: () => program.getTypeChecker(),
        };
    return analyzeFile(analyzerProgram, source).filter((finding) => finding.ruleId === 'a11y-iframe-missing-title');
  } finally {
    fs.rmSync(root, { recursive: true, force: true });
  }
}

test('reports an unnamed mapped iframe at the renderer with a witnessed route and closed projected props', () => {
  const [entry] = findings();
  assert.equal(entry?.line, 2);
  assert.ok(Array.isArray(entry?.related));
  assert.equal(entry.related.length, 4);
});

test('keeps the unknown spread silent without a project AST source list', () => {
  assert.deepEqual(findings({}, false), []);
});

test('destructured require bindings cannot prove the schema export as a TypeScript alias', () => {
  const load = base['load.ts'].replace('import { z } from "zod";', 'const { z } = require("zod");');
  assert.deepEqual(findings({ 'load.ts': load }), []);
});

test('a statically false local guard preserves the route to the iframe', () => {
  for (const loading of ['false', 'true', 'external']) {
    const view = base['View.tsx'].replace(
      'const { source }',
      `const loading = ${loading}; if (loading) return null; const { source }`,
    );
    assert.equal(findings({ 'View.tsx': view }).length, loading === 'false' ? 1 : 0);
  }
});

test('requires a source-proven falsy guard on the same caller result', () => {
  const view = base['View.tsx'].replace('const { source }', 'if (props.disabled) return null; const { source }');
  for (const disabled of ['false as const', 'true', 'external']) {
    const load = base['load.ts'].replace('return { source', `return { disabled: ${disabled}, source`);
    assert.equal(findings({ 'View.tsx': view, 'load.ts': load }).length, disabled === 'false as const' ? 1 : 0);
  }
});

test('preserves the witness when the producer only rewrites string items', () => {
  const map =
    'if (data.items) { data.items = data.items.map(item => { if (typeof item === "string") { return `/media/${item}`; } return item; }); }';
  const changed =
    'if (data.items) { data.items = data.items.map(item => { if (typeof item === "string") { return format(item); } return rewrite(item); }); }';
  assert.equal(findings({ 'load.ts': base['load.ts'].replace('return { source', map + ' return { source') }).length, 1);
  assert.deepEqual(
    findings({ 'load.ts': base['load.ts'].replace('return { source', changed + ' return { source') }),
    [],
  );
});

test('declines a non-route, fixture route or discarded JSX value', () => {
  assert.deepEqual(findings({}, true, false), []);
  assert.deepEqual(
    findings({
      'app/catalog/page.tsx': '',
      'tests/fixtures/app/catalog/page.tsx': base['app/catalog/page.tsx'].replaceAll('../../', '../../../../'),
    }),
    [],
  );
  for (const overrides of [
    {
      'Wrapper.tsx': base['Wrapper.tsx']
        .replace('return <Main>', 'const unused = () => <Main>')
        .replace('</Main>; }', '</Main>; return null; }'),
    },
    {
      'app/catalog/page.tsx': base['app/catalog/page.tsx'].replace(
        'return <View {...props} />;',
        'return [<View {...props} />, null][1];',
      ),
    },
    { 'Frame.tsx': base['Frame.tsx'].replace('items.map(', 'void items.map(') },
    { 'Frame.tsx': base['Frame.tsx'].replace('<iframe {...item.frame} />', '[<iframe {...item.frame} />, null][1]') },
    {
      'Frame.tsx': base['Frame.tsx']
        .replace('=> <div>', '=> { items.length = 0; return <div>')
        .replace('</div>;', '</div>; };'),
    },
  ])
    assert.deepEqual(findings(overrides), [], JSON.stringify(overrides));
});

test('requires a viable producer return and an unmodified schema', () => {
  const page = base['app/catalog/page.tsx'];
  const load = base['load.ts'];
  assert.deepEqual(
    findings({
      'load.ts': load.replace('const { data }', 'if (input === "catalog") return null; const { data }'),
      'app/catalog/page.tsx': page.replace('load(raw)', 'load("catalog")'),
    }),
    [],
  );
  for (const input of ['{ data: { items: [] } }', '{ data: { items: ["image"] } }'])
    assert.deepEqual(findings({ 'app/catalog/page.tsx': page.replace('load(raw)', `load(${input})`) }), []);
  assert.equal(
    findings({
      'app/catalog/page.tsx': page.replace('load(raw)', 'load({ data: { items: [{ frame: { src: "/" } }] } })'),
    }).length,
    1,
  );
  for (const overrides of [
    { 'load.ts': load.replace('const { data }', 'Object.assign(schema, { parse: customParse }); const { data }') },
    { 'load.ts': load.replace('const { data }', 'if (1) return { source: external }; const { data }') },
    {
      'load.ts': load.replace('const { data }', 'if (input === "catalog") return { source: external }; const { data }'),
    },
    {
      'load.ts':
        load.replace('async function load(input: unknown)', 'let load = async (input: unknown) =>') + 'load = other;',
    },
    {
      'load.ts': load.replace(
        'return { source',
        'if (data.items) { data.items = data.items.map(item => { if (typeof item === "string") { return { frame: { src: "/", title: "Reports" } }; } return item; }); } return { source',
      ),
    },
  ])
    assert.deepEqual(findings(overrides), [], JSON.stringify(overrides));
});

test('requires evidence for negated and unsupported rendering guards', () => {
  const view = base['View.tsx'].replace('const { source }', 'if (!props.enabled) return null; const { source }');
  for (const enabled of ['true', 'false', 'external']) {
    const load = base['load.ts'].replace('return { source', `return { enabled: ${enabled}, source`);
    assert.equal(findings({ 'View.tsx': view, 'load.ts': load }).length, enabled === 'true' ? 1 : 0);
  }
  assert.deepEqual(findings({ 'View.tsx': view.replace('!props.enabled', 'opaque()') }), []);
  const guardedChildren = view.replace('!props.enabled', 'props.children');
  const propsWithChildren = base['load.ts'].replace('return { source', 'return { children: false, source');
  assert.equal(findings({ 'View.tsx': guardedChildren, 'load.ts': propsWithChildren }).length, 1);
  assert.deepEqual(
    findings({
      'View.tsx': guardedChildren,
      'load.ts': propsWithChildren,
      'app/catalog/page.tsx': base['app/catalog/page.tsx'].replace('<View {...props} />', '<View {...props}> </View>'),
    }),
    [],
  );
});

test('withholds the spread diagnostic when a name, escape, guard or child rewrite can intervene', () => {
  for (const controls of [
    { 'Frame.tsx': base['Frame.tsx'].replace('...item.frame} />', '...item.frame} title="Reports" />') },
    { 'load.ts': base['load.ts'].replace('src: z.string()', 'src: z.string(), title: z.string().optional()') },
    { 'load.ts': base['load.ts'].replace('src: z.string()', 'src: z.never()') },
    {
      'load.ts': base['load.ts'].replace(
        'frame: z.object({ src: z.string() })',
        'frame: z.object({ src: z.string() }).passthrough()',
      ),
    },
    { 'load.ts': base['load.ts'].replace('return { source', 'rewrite(data); return { source') },
    { 'load.ts': base['load.ts'].replace('return { source', 'if (true) return null; return { source') },
    { 'View.tsx': base['View.tsx'].replace('source.data.items as string[]', 'external') },
    { 'View.tsx': base['View.tsx'].replace('return <Wrapper', 'rewrite(source.data.items); return <Wrapper') },
    { 'View.tsx': base['View.tsx'].replace('return <Wrapper', 'if (true) return null; return <Wrapper') },
    { 'Wrapper.tsx': base['Wrapper.tsx'].replace('<main>{children}</main>', '<main />') },
    { 'app/catalog/page.tsx': base['app/catalog/page.tsx'].replace('export default', 'export') },
    { 'Frame.tsx': base['Frame.tsx'].replace('items ? items.map', 'false ? items.map') },
    {
      'Frame.tsx': base['Frame.tsx'].replace(
        '<iframe {...item.frame} />',
        '<div hidden><iframe {...item.frame} /></div>',
      ),
    },
    {
      'Frame.tsx': base['Frame.tsx'].replace(
        'typeof item === "object"',
        'typeof item === "object" && item.frame.title',
      ),
    },
  ])
    assert.deepEqual(findings(controls), [], JSON.stringify(controls));
});
