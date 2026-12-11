import assert from 'node:assert/strict';
import test from 'node:test';
import path from 'node:path';
import ts from 'typescript';
import { analyzeFile } from '../../lib/accessibility/analyze.js';
import type { Finding } from '../../lib/shared/types.js';
import { withProgram } from '../performance/helpers.js';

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

function findings(overrides: Partial<typeof base> = {}, exposeProjectSources = true): Finding[] {
  return withProgram(
    '',
    { ...base, ...overrides },
    (program) => {
      const source = program.getSourceFiles?.().find((file) => path.basename(file.fileName) === 'Frame.tsx');
      assert.ok(source);
      const analyzerProgram = exposeProjectSources
        ? program
        : {
            getCompilerOptions: () => program.getCompilerOptions(),
            getTypeChecker: () => program.getTypeChecker(),
          };
      return analyzeFile(analyzerProgram, source).filter((finding) => finding.ruleId === 'a11y-iframe-missing-title');
    },
    { jsx: ts.JsxEmit.Preserve, module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler },
  );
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

test('requires a source-proven falsy guard on the same caller result', () => {
  const view = base['View.tsx'].replace('const { source }', 'if (props.disabled) return null; const { source }');
  for (const disabled of ['false as const', 'true', 'external']) {
    const load = base['load.ts'].replace('return { source', `return { disabled: ${disabled}, source`);
    assert.equal(findings({ 'View.tsx': view, 'load.ts': load }).length, disabled === 'false as const' ? 1 : 0);
  }
});

test('preserves the witness when the producer only rewrites string items', () => {
  const map =
    'if (data.items) { data.items = data.items.map(item => { if (typeof item === "string") { return format(item); } return item; }); }';
  const changed =
    'if (data.items) { data.items = data.items.map(item => { if (typeof item === "string") { return format(item); } return rewrite(item); }); }';
  assert.equal(findings({ 'load.ts': base['load.ts'].replace('return { source', map + ' return { source') }).length, 1);
  assert.deepEqual(
    findings({ 'load.ts': base['load.ts'].replace('return { source', changed + ' return { source') }),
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
