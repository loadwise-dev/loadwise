import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory, tempProject } from '../shared/temp-project.js';
import ts from 'typescript';
import { checkSizeLimits } from '../../lib/maintainability/quality/size-limits.js';
import parameters from '../../lib/maintainability/site-fixes/parameters.js';
import { buildFix, createFileCache } from '../../lib/maintainability/cli/site-fix.js';
import { applyFix } from '../../lib/maintainability/cli/apply-fix.js';
import { recordWrite } from '../types/recorded-write.js';

const signature = 'const draw = (a: number, b: number, c: number, d: number, e: number, scale = 1) =>';
const source = [
  'export function render() {',
  '  const log: number[] = [];',
  '  const step = (n: number) => (log.push(n), n);',
  '  ' + signature,
  '    [a, b, c, d, e].map(value => value * scale);',
  '  const first = draw(step(1), step(2), step(3), step(4), step(5));',
  '  const second = draw(1, 2, 3, 4, 5, step(6));',
  '  return [first, second, log];',
  '}',
].join('\n');

function fixes(text: string, filename = 'render.ts') {
  const sourceFile = ts.createSourceFile(filename, text, ts.ScriptTarget.Latest, true);
  const entry = {
    text,
    sourceFile,
    absolute: filename,
    filename,
    lineStarts: [...sourceFile.getLineStarts()],
    scriptKind: sourceFile.scriptKind,
  };
  return checkSizeLimits(sourceFile, filename)
    .filter((finding) => finding.ruleId === 'long-parameter-list')
    .map((finding) => buildFix(finding, () => entry));
}

function evaluate(text: string) {
  const exports: { render?: () => unknown } = {};
  const compiled = ts.transpileModule(text, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  });
  new Function('exports', compiled.outputText)(exports);
  assert.ok(exports.render, 'expected the module to export render');
  return exports.render();
}

test('private methods require direct, resolved calls and preserve optional arguments and defaults', (context) => {
  const root = tempDirectory(context, 'loadwise-parameter-scope-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"private":true}');
  const filename = 'render.ts';
  const source = [
    'export class Drawing {',
    '  private line(a: number, b: number, c: number, d?: number, e?: number, scale = 2) {',
    '    return [a, b, c, d, e, scale];',
    '  }',
    '  render() { return [this.line(1, 2, 3, undefined), this.line(2, 3, 4, 5, 6, 7)]; }',
    '}',
    'export const render = () => new Drawing().render();',
  ].join('\n');
  function methodFix(text: string) {
    fs.writeFileSync(path.join(root, filename), text);
    const load = createFileCache(root);
    const loaded = load(filename);
    assert.ok(loaded?.sourceFile);
    const [finding] = checkSizeLimits(loaded.sourceFile, filename);
    return buildFix(finding, load);
  }
  for (const text of [source, source.replace('private line', '#line').replaceAll('this.line', 'this.#line')]) {
    const fix = methodFix(text);
    assert.ok(fix);
    assert.equal(Boolean(fix.requiresReview), text === source);
    const recorder = recordWrite();
    applyFix(fix, { readFile: () => text, writeFile: recorder.writeFile });
    const after = recorder.written();
    assert.deepEqual(evaluate(after), evaluate(text));
    assert.deepEqual(fixes(after), []);
  }
  for (const changed of [
    source.replace('private line', 'public line'),
    source.replace('return [a, b', 'return [arguments.length, a, b'),
    source.replace('return [this.line', 'observe(this.line); return [this.line'),
    source.replace('return [this.line', 'this[key](); return [this.line'),
    source.replace('return [this.line', "return [this['line']"),
  ])
    assert.equal(methodFix(changed), undefined);
  fs.writeFileSync(path.join(root, 'consumer.ts'), "import {Drawing} from './render'; new Drawing()['line'](1,2,3,4);");
  assert.equal(methodFix(source), undefined);
});

test('the parameter builder excludes a TypeScript receiver before aligning arguments', () => {
  const text = [
    'export class Drawing {',
    '  #line(this: Drawing, a: number, b: number, c: number, d: number, e: number, f: number) {',
    '    return [a, b, c, d, e, f];',
    '  }',
    '  render() { return this.#line(1, 2, 3, 4, 5, 6); }',
    '}',
  ].join('\n');
  const sourceFile = ts.createSourceFile('drawing.ts', text, ts.ScriptTarget.Latest, true);
  const [drawing] = sourceFile.statements;
  assert.ok(ts.isClassDeclaration(drawing));
  const [finding] = checkSizeLimits(sourceFile, sourceFile.fileName);
  const build = parameters['long-parameter-list'];
  assert.equal(build({ finding, node: drawing.members[0], sourceFile, load: () => null }), undefined);
});

test('nested inherited JSONC compiler settings preserve explicit undefined in optional parameters', (context) => {
  const file = 'packages/renderer/render.ts';
  const root = tempProject(context, {
    'base.json': '{/* shared */"compilerOptions":{"exactOptionalPropertyTypes":true,}}',
    'packages/renderer/tsconfig.json': '{"extends":"../../base.json"}',
    [file]: source,
  });
  const load = createFileCache(root);
  const parsed = load(file)?.sourceFile;
  assert.ok(parsed);
  const [finding] = checkSizeLimits(parsed, file);
  const fix = buildFix(finding, load);
  assert.ok(fix?.changes.some(({ after }) => after.includes('scale?: number | undefined')));
});

test('names required arguments at every local call, preserves defaults, evaluation order and returned values', () => {
  const [fix] = fixes(source);
  assert.ok(fix);
  const recorder = recordWrite();
  const result = applyFix(fix, { readFile: () => source, writeFile: recorder.writeFile });
  assert.equal(result.error, undefined);
  const after = recorder.written();
  assert.match(after, /draw\(\{ a: step\(1\)/);
  assert.deepEqual(evaluate(after), evaluate(source));
  assert.deepEqual(fixes(after), []);
});

test('leaves a public or escaped helper, dynamic calls and ambiguous arguments alone', () => {
  for (const changed of [
    source.replace('const first = draw', 'observe(draw); const first = draw'),
    source.replace('const first = draw', 'eval("draw"); const first = draw'),
    source.replace('const first = draw', 'const arity = draw.length; const first = draw'),
    source.replace('draw(step(1)', 'draw(...values'),
    source.replace('draw(step(1)', 'draw(() => 1'),
    source.replace('draw(step(1)', 'draw(/* preserve */step(1)').replace('step(2)', 'step(2) /* note */'),
    source.replace('a: number', '__proto__: number'),
    source.replace('b: number', 'b: typeof a'),
    source.replace(signature, signature.replace('const draw =', 'const draw: Callable =')),
    'export ' + signature + ' a;',
  ])
    assert.deepEqual(fixes(changed), [undefined]);
});

const drawingModule = [
  "'use strict';",
  'const log = [];',
  'const step = (n) => (log.push(n), n);',
  'function draw(callback, { width }, height, depth, opacity, scale = 2) {',
  '  if (width === 0) return [callback.name, height, depth, opacity, scale];',
  '  return draw(callback, { width: 0 }, height, depth, opacity, scale);',
  '}',
  'exports.render = () => [draw(() => 1, { width: step(1) }, step(2), step(3), step(4)), log];',
].join('\n');

test('groups private CommonJS arguments at direct and recursive calls while preserving defaults and evaluation order', () => {
  const [fix] = fixes(drawingModule, 'drawing.cjs');
  assert.ok(fix);
  assert.ok(!fix.requiresReview);
  const recorder = recordWrite();
  applyFix(fix, { readFile: () => drawingModule, writeFile: recorder.writeFile });
  const rewritten = recorder.written();
  assert.match(rewritten, /draw\(callback, \{ width \}, \{ height, depth, opacity \}, scale = 2\)/);
  assert.deepEqual(evaluate(rewritten), evaluate(drawingModule));
  assert.deepEqual(fixes(rewritten, 'drawing.cjs'), []);
});

test('preserves JavaScript signatures exposed to outside callers, reflection, JSDoc or dynamic lookup', () => {
  for (const changed of [
    drawingModule + '\nexports.draw = draw;',
    drawingModule + '\nconst alias = draw;',
    drawingModule + '\nvoid draw.length;',
    drawingModule + '\nvoid eval("draw");',
    drawingModule.replace('if (width', 'void arguments.length; if (width'),
    drawingModule.replace('function draw', '/** @param {Function} callback */\nfunction draw'),
    drawingModule.replace(
      '}, height, depth, opacity, scale = 2)',
      '}, /** @type {number} */ height, depth, opacity, scale = 2)',
    ),
    drawingModule.replace("'use strict';", ''),
    drawingModule.replace('draw(() => 1, { width: step(1) }', 'draw(...values, { width: step(1) }'),
  ])
    assert.deepEqual(fixes(changed, 'drawing.cjs'), [undefined]);
  assert.deepEqual(fixes(drawingModule, 'browser-script.js'), [undefined]);
  const simple = 'function draw(a, b, c, d, e, f) { "use strict"; return a; }\ndraw(1, 2, 3, 4, 5, 6);';
  assert.deepEqual(fixes("'use strict';\n" + simple, 'drawing.cjs'), [undefined]);
});
