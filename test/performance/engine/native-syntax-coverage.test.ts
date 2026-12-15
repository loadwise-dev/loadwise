// Rules read the compiler through the live `ts` binding, which is the native adapter under
// `--engine native`. A `ts.*` member the adapter lacks throws for every file the rule visits, and
// the checker then skips the whole file, so each member a rule reads must exist on the adapter.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { executable, requireNative } from '../../../lib/performance/engine/native-runtime.js';
import { withSyntax } from '../../../lib/shared/analysis/compiler.js';
import { adaptProgram } from '../../../lib/performance/engine/native-checker.js';
import { checkReactBugs } from '../../../lib/reliability/react-bugs.js';
import { checkSignalMutations } from '../../../lib/reliability/signal-mutation.js';
import type smallRewrites from '../../../lib/performance/site-fixes/small-rewrites.js';
import { packageRoot } from '../../../lib/shared/package-root.js';
import { requireNativeSourceFile } from '../../types/native-program.js';
import { withProgram } from '../helpers.js';

const [major, minor] = process.versions.node.split('.').map(Number);
let skip: string | false = major < 22 || (major === 22 && minor < 13) ? 'native requires Node 22.13+' : false;
try {
  if (!skip) executable();
} catch {
  skip = 'optional native compiler is absent';
}

// Site fixes run inside `withSyntax(bundled, ...)`, and the contracts command never selects the
// native compiler, so their members come from the bundled module.
const bundledOnly = [/^lib\/(performance|reliability|security)\/site-fixes\//, /^lib\/performance\/contracts\//];
const usesLiveBinding = /import \{[^}]*\bts\b[^}]*\} from '[./]+(performance\/)?engine\/compiler\.js'/;

function sourceFiles(folder: string): string[] {
  return fs.readdirSync(folder, { withFileTypes: true }).flatMap((entry) => {
    const file = path.join(folder, entry.name);
    if (entry.isDirectory()) return entry.name === 'vendor' ? [] : sourceFiles(file);
    return /\.c?ts$/.test(entry.name) && !entry.name.endsWith('.d.ts') ? [file] : [];
  });
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

// The members `sourceFile` reads that `adapter` cannot supply, each with its line.
function missingMembers(sourceFile: ts.SourceFile, adapter: object): { line: number; member: string }[] {
  const missing: { line: number; member: string }[] = [];
  const visit = (node: ts.Node): void => {
    if (ts.isPropertyAccessExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'ts') {
      const member = node.name.text;
      const parent = node.parent;
      const nested = ts.isPropertyAccessExpression(parent) && parent.expression === node ? parent : undefined;
      const optionalCall = ts.isCallExpression(parent) && parent.expression === node ? parent : undefined;
      const value: unknown = Reflect.get(adapter, member);
      // `ts.Enum?.Member ?? fallback` and `ts.helper?.()` already tolerate a missing member.
      const tolerated = (nested ?? optionalCall)?.questionDotToken !== undefined;
      let absent: string | undefined;
      if (value === undefined && !tolerated) absent = member;
      else if (nested && !tolerated && isRecord(value) && !(nested.name.text in value))
        absent = `${member}.${nested.name.text}`;
      if (absent) {
        const line = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line + 1;
        missing.push({ line, member: `ts.${absent}` });
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sourceFile);
  return missing;
}

test('a missing member is tolerated behind an optional call, not a direct one', () => {
  const source = 'ts.createProgram?.([], {});\nts.createProgram([], {});';
  const sourceFile = ts.createSourceFile('sample.ts', source, ts.ScriptTarget.Latest, true);
  assert.deepEqual(missingMembers(sourceFile, {}), [{ line: 2, member: 'ts.createProgram' }]);
});

test('an absent enum member is tolerated behind `?.`, not a plain access', () => {
  const source = 'ts.SyntaxKind?.Missing ?? 0;\nts.SyntaxKind.Missing;';
  const sourceFile = ts.createSourceFile('sample.ts', source, ts.ScriptTarget.Latest, true);
  assert.deepEqual(missingMembers(sourceFile, { SyntaxKind: {} }), [{ line: 2, member: 'ts.SyntaxKind.Missing' }]);
});

test('every ts member a rule reads exists on the native syntax adapter', { skip }, async () => {
  const { default: nativeSyntax } = await import('../../../lib/performance/engine/native-syntax.js');
  const missing: string[] = [];
  for (const file of sourceFiles(path.join(packageRoot, 'lib'))) {
    const relative = path.relative(packageRoot, file).replaceAll('\\', '/');
    const text = fs.readFileSync(file, 'utf8');
    if (!usesLiveBinding.test(text) || bundledOnly.some((pattern) => pattern.test(relative))) continue;
    const sourceFile = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
    for (const { line, member } of missingMembers(sourceFile, nativeSyntax))
      missing.push(`${relative}:${line} ${member}`);
  }
  assert.deepEqual(missing, []);
});

test('findAncestor treats false, true and quit as TypeScript does', { skip }, async () => {
  const { default: nativeSyntax } = await import('../../../lib/performance/engine/native-syntax.js');
  const sourceFile = ts.createSourceFile('sample.ts', 'value;', ts.ScriptTarget.Latest, true);
  const [statement] = sourceFile.statements;
  assert.ok(statement && ts.isExpressionStatement(statement));
  for (const verdict of [false, true, 'quit'] as const) {
    const walk = (findAncestor: typeof ts.findAncestor): { match: ts.Node | undefined; visited: ts.Node[] } => {
      const visited: ts.Node[] = [];
      const match: ts.Node | undefined = findAncestor(statement.expression, (node): boolean | 'quit' => {
        visited.push(node);
        return node === statement ? verdict : false;
      });
      return { match, visited };
    };
    assert.deepEqual(walk(nativeSyntax.findAncestor), walk(ts.findAncestor), `verdict ${verdict}`);
  }
});

test('the count comparison table handles bundled tokens when loaded during native analysis', { skip }, async () => {
  const { default: nativeSyntax } = await import('../../../lib/performance/engine/native-syntax.js');
  // Load synchronously so the builder initializes its token maps before withSyntax restores the compiler.
  const load = createRequire(import.meta.url);
  const builders: typeof smallRewrites = withSyntax(
    nativeSyntax,
    () => load('../../../lib/performance/site-fixes/small-rewrites.js').default,
  );
  const source = 'const found = (await prisma.user.count()) > 0;';
  const file = ts.createSourceFile('query.ts', source, ts.ScriptTarget.Latest, true);
  const node = ts.getTokenAtPosition(file, source.indexOf('count'));
  const ruleId = 'prisma-count-for-existence';
  const fix = builders[ruleId]({
    finding: { ruleId, message: '', idField: 'id' },
    node,
    load: () => null,
  });
  assert.equal(fix?.edits?.[0].text, '(await prisma.user.findFirst({ select: { id: true } })) !== null');
});

test('short-circuited signal notifications remain conditional across compiler switches', { skip }, async () => {
  const { withNativeFixture } = await import('../native-fixture.js');
  const source = `import { createSignal } from 'solid-js';
    export function List(ready: boolean) {
      const [items, setItems] = createSignal<string[]>([]);
      const conditional = () => setItems(previous => { previous.push('x'); ready && setItems([...previous]); return previous; });
      const definite = () => setItems(previous => { previous.push('x'); setItems([...previous]); return previous; });
      return { conditional, definite };
    }`;
  const files = {
    'node_modules/solid-js/index.d.ts':
      'export declare function createSignal<T>(value: T): [() => T, (value: T | ((previous: T) => T)) => void];',
  };
  const bundledLines = () =>
    withProgram(source, files, (program, file) =>
      checkSignalMutations(file, 'main.ts', program.getTypeChecker()).map(({ line }) => line),
    );
  assert.deepEqual(bundledLines(), [4]);
  const nativeLines = withNativeFixture('main.ts', { ...files, 'main.ts': source }, (program, file) =>
    checkSignalMutations(file, 'main.ts', program.getTypeChecker()).map(({ line }) => line),
  );
  assert.deepEqual(nativeLines, [4]);
  assert.deepEqual(bundledLines(), [4]);
});

test('native literal await analysis distinguishes increment operators from adjacent tokens', { skip }, async () => {
  const { lint } = await import('../native-fixture.js');
  const source = `declare function read(): Promise<number>;
    async function load(count: number) {
      const first = [await read(), ++count, await read()];
      return [await read(), count, await read()];
    }`;
  const findings = lint(source, {}).filter(({ ruleId }) => ruleId === 'serial-awaits-in-literal');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4],
  );
});

test('react-state-mutated-in-place judges joined writes and empty lists alike on both engines', { skip }, async () => {
  const { default: nativeSyntax } = await import('../../../lib/performance/engine/native-syntax.js');
  const root = path.join(packageRoot, 'test/performance/virtual-project');
  const main = path.join(root, 'main.ts');
  const view = (statements: string): string => `import { useState } from 'react';
    declare function load(id: number): Promise<number>;
    export function View() {
      const [items, setItems] = useState<number[]>([]);
      async function update() { ${statements} }
      return update;
    }`;
  const react = 'export declare function useState<T>(initial: T): [T, (value: T) => void];';
  const nativeRules = (source: string): string[] => {
    const { API, ModuleKind, ModuleResolutionKind } = requireNative('typescript/sync');
    const { ScriptTarget } = requireNative('typescript/ast');
    const { createFileSystemWithLib } = requireNative('typescript/fs');
    const api = new API();
    try {
      const snapshot = api.createSnapshot({
        fileSystem: createFileSystemWithLib([
          [main, source],
          [path.join(root, 'node_modules/react/index.d.ts'), react],
        ]),
        createPrograms: [
          {
            rootFiles: [main],
            compilerOptions: {
              target: ScriptTarget.ES2022,
              module: ModuleKind.NodeNext,
              moduleResolution: ModuleResolutionKind.NodeNext,
              strict: true,
              skipLibCheck: true,
              types: [],
              lib: ['es2022'],
            },
          },
        ],
      });
      try {
        const program = snapshot.operation.createdPrograms[0];
        try {
          const checker = adaptProgram(program, { strict: true }).getTypeChecker();
          const sourceFile = requireNativeSourceFile(program, main);
          return withSyntax(nativeSyntax, () =>
            checkReactBugs(sourceFile, 'main.ts', checker).map(({ ruleId }) => ruleId),
          );
        } finally {
          program.dispose();
        }
      } finally {
        snapshot.dispose();
      }
    } finally {
      api.close();
    }
  };
  const bundledRules = (source: string): string[] =>
    withProgram(source, { 'node_modules/react/index.d.ts': react }, (program, sourceFile) =>
      checkReactBugs(sourceFile, 'main.ts', program.getTypeChecker()).map(({ ruleId }) => ruleId),
    );
  const all = 'await Promise.all([load(0).then(() => items.push(0))]);';
  const inTry = (work: string): string => `try { ${work} } catch { setItems(items); }`;
  const expected: [string, number][] = [
    [inTry('await (async () => { await load(1); items.push(1); })(); await Promise.reject(2);'), 1],
    [inTry('await load(1).then(() => items.push(1)); await Promise.reject(2);'), 1],
    [inTry('load(1).then(() => items.push(1)); await Promise.reject(2);'), 0],
    [inTry('await Promise.all([Promise.reject(0), load(1).then(() => items.push(1))]);'), 0],
    [inTry(`${all} await load(2);`), 1],
    [inTry('for (const row of [1]) { if (row) throw new Error(); items.push(row); }'), 1],
    ['[1].forEach(() => items!.push(1)); setItems(items);', 1],
    ['[].forEach(() => items!.push(1)); setItems(items);', 0],
    ['([] as number[]).map(() => items.push(1)); setItems(items);', 0],
    ['for (const row of [1, 2]) { if (row) { items.push(row); continue; } setItems(items); }', 1],
    ['rows: for (const row of [1]) { switch (row) { case 1: items.push(row); continue rows; } setItems(items); }', 0],
    ['try { await load(1); } catch { items.push(1); return; } finally {} setItems(items);', 0],
    ['false ?? items.push(1); true || items.push(1); setItems(items);', 0],
    ['null ?? items.push(1); setItems(items);', 1],
    [
      'const kind = await load(1); switch (kind) { case 1: case 2: if (kind === 1) items.push(1); if (kind === 1) break; case 3: setItems(items); }',
      0,
    ],
  ];
  for (const [statements, count] of expected) {
    const rules = Array<string>(count).fill('react-state-mutated-in-place');
    assert.deepEqual(bundledRules(view(statements)), rules, `bundled: ${statements}`);
    assert.deepEqual(nativeRules(view(statements)), rules, `native: ${statements}`);
  }
});
