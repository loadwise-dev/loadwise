import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const collectPhase5SecurityFindings = createAnalyzer([phase5Rules]);

function sandboxFindings(source: string) {
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectPhase5SecurityFindings(program, sourceFile).filter((finding) => finding.ruleId === 'vm-sandbox-escape'),
  );
}

function expressRoute(imports: string, body: string) {
  return [
    'import express from "express";',
    imports,
    'const app = express();',
    'app.post("/run", (req, res) => {',
    `  res.json(${body});`,
    '});',
  ].join('\n');
}

test('vm-sandbox-escape: reports safe-eval on request data and on untraced code', () => {
  const traced = sandboxFindings(expressRoute('import safeEval from "safe-eval";', 'safeEval(req.body.expr)'));
  assert.equal(traced.length, 1);
  assert.ok(traced[0].trace, 'a request-data finding carries its trace');
  assert.match(traced[0].message, /`safe-eval` is not a sandbox/);
  assert.equal(
    sandboxFindings('const safeEval = require("safe-eval");\nexport const run = (code) => safeEval(code, {});').length,
    1,
  );
  assert.equal(sandboxFindings('export const run = (code) => require("safe-eval")(code);').length, 1);
});

test('vm-sandbox-escape: allows safe-eval on fixed text', () => {
  assert.deepEqual(sandboxFindings('import safeEval from "safe-eval";\nsafeEval("1 + 2", { x: 1 });'), []);
  assert.deepEqual(sandboxFindings('import safeEval from "safe-eval";\nconst EXPR = "a * 2";\nsafeEval(EXPR);'), []);
});

test('vm-sandbox-escape: reports notevil default and eval export', () => {
  assert.equal(sandboxFindings(expressRoute('import notevil from "notevil";', 'notevil(req.query.q)')).length, 1);
  assert.equal(
    sandboxFindings('const notevil = require("notevil");\nexport const run = (code) => notevil.eval(code);').length,
    1,
  );
  assert.equal(
    sandboxFindings('const { eval: evaluate } = require("notevil");\nexport const run = (code) => evaluate(code);')
      .length,
    1,
  );
});

test('vm-sandbox-escape: allows notevil on fixed text and other exports', () => {
  assert.deepEqual(sandboxFindings('import notevil from "notevil";\nnotevil("1 + 2");'), []);
  assert.deepEqual(
    sandboxFindings('const notevil = require("notevil");\nexport const make = (x) => notevil.FunctionFactory(x);'),
    [],
  );
});

test('vm-sandbox-escape: reports static-eval only on request data', () => {
  const imports = 'import evaluate from "static-eval";\nimport { parse } from "esprima";';
  assert.equal(sandboxFindings(expressRoute(imports, 'evaluate(parse(req.body.expr).body[0].expression)')).length, 1);
  assert.deepEqual(
    sandboxFindings(`${imports}\nexport const fold = (src) => evaluate(parse(src).body[0].expression);`),
    [],
  );
});

test('vm-sandbox-escape: ignores a local function named like the packages', () => {
  assert.deepEqual(
    sandboxFindings('// safe-eval\nfunction safeEval(code) { return code; }\nexport const run = (c) => safeEval(c);'),
    [],
  );
});

test('vm-sandbox-escape: reports notevil.eval on an inline require', () => {
  assert.equal(sandboxFindings('export const run = (code) => require("notevil").eval(code);').length, 1);
});

test('vm-sandbox-escape: allows safe-eval on joined literals and templates', () => {
  assert.deepEqual(sandboxFindings('import safeEval from "safe-eval";\nsafeEval("1 + " + "2");'), []);
  assert.deepEqual(
    sandboxFindings(
      'import notevil from "notevil";\nconst BASE = `price`;\nconst EXPR = BASE + " * 2";\nnotevil(EXPR);',
    ),
    [],
  );
});

test('vm-sandbox-escape: static-eval follows const aliases to the parser and ignores request values in vars', () => {
  const imports = 'import evaluate from "static-eval";\nimport { parse } from "esprima";';
  const viaConsts = [
    imports,
    'import express from "express";',
    'const app = express();',
    'app.post("/run", (req, res) => {',
    '  const program = parse(req.body.expr);',
    '  const statement = program.body[0];',
    '  res.json(evaluate(statement.expression));',
    '});',
  ].join('\n');
  assert.equal(sandboxFindings(viaConsts).length, 1);
  assert.deepEqual(
    sandboxFindings(
      expressRoute(imports, 'evaluate(parse("price * 2").body[0].expression, { price: req.body.price })'),
    ),
    [],
  );
});

test('vm-sandbox-escape: reports `new`, `.call` and `.apply` on the evaluators', () => {
  const imports = 'import safeEval from "safe-eval";';
  assert.equal(sandboxFindings(expressRoute(imports, 'new safeEval(req.body.expr)')).length, 1);
  assert.equal(sandboxFindings(expressRoute(imports, 'safeEval.call(null, req.body.expr)')).length, 1);
  assert.equal(sandboxFindings(expressRoute(imports, 'safeEval.apply(null, [req.body.expr, {}])')).length, 1);
  assert.equal(
    sandboxFindings('import notevil from "notevil";\nexport const run = (code) => notevil.eval.call(notevil, code);')
      .length,
    1,
  );
});

test('vm-sandbox-escape: allows `new`, `.call` and `.apply` on fixed text', () => {
  const imports = 'import safeEval from "safe-eval";';
  assert.deepEqual(sandboxFindings(`${imports}\nnew safeEval("1 + 2");`), []);
  assert.deepEqual(sandboxFindings(`${imports}\nsafeEval.call(null, "1 + 2");`), []);
  assert.deepEqual(sandboxFindings(`${imports}\nsafeEval.apply(null, ["1 + 2"]);`), []);
  assert.deepEqual(sandboxFindings(`${imports}\nexport const run = (args) => safeEval.apply(null, args);`), []);
});

test('vm-sandbox-escape: reports element access and packages loaded with await import', () => {
  assert.equal(sandboxFindings('export const run = (code) => require("notevil")["eval"](code);').length, 1);
  assert.equal(
    sandboxFindings('export const run = async (code) => (await import("safe-eval")).default(code);').length,
    1,
  );
  assert.equal(
    sandboxFindings(
      'export async function run(code) {\n  const { default: safeEval } = await import("safe-eval");\n  return safeEval(code);\n}',
    ).length,
    1,
  );
  assert.equal(
    sandboxFindings(
      'export async function run(code) {\n  const notevil = await import("notevil");\n  return notevil.eval(code);\n}',
    ).length,
    1,
  );
});

test('vm-sandbox-escape: allows other exports and fixed text through element access and await import', () => {
  assert.deepEqual(sandboxFindings('export const make = (x) => require("notevil")["FunctionFactory"](x);'), []);
  assert.deepEqual(
    sandboxFindings(
      'export async function run() {\n  const notevil = await import("notevil");\n  return notevil.eval("1 + 2");\n}',
    ),
    [],
  );
});

test('vm-sandbox-escape: static-eval follows `let` locals and destructured parser results', () => {
  const imports =
    'import evaluate from "static-eval";\nimport { parse } from "esprima";\nimport express from "express";';
  const route = (...body: string[]) =>
    [imports, 'const app = express();', 'app.post("/run", (req, res) => {', ...body, '});'].join('\n');
  assert.equal(
    sandboxFindings(route('  let program = parse(req.body.expr);', '  res.json(evaluate(program.body[0].expression));'))
      .length,
    1,
  );
  assert.equal(
    sandboxFindings(route('  const { body } = parse(req.body.expr);', '  res.json(evaluate(body[0].expression));'))
      .length,
    1,
  );
  assert.equal(
    sandboxFindings(
      route('  const [statement] = parse(req.body.expr).body;', '  res.json(evaluate(statement.expression));'),
    ).length,
    1,
  );
  assert.deepEqual(
    sandboxFindings(
      route(
        '  let program = parse(req.body.expr);',
        '  program = parse("price * 2");',
        '  res.json(evaluate(program.body[0].expression));',
      ),
    ),
    [],
  );
  assert.deepEqual(
    sandboxFindings(
      route(
        '  var program = parse(req.body.expr);',
        '  var program = parse("price * 2");',
        '  res.json(evaluate(program.body[0].expression));',
      ),
    ),
    [],
  );
});

test('vm-sandbox-escape: request data as the scope of fixed safe-eval code stays reported, like the vm branch', () => {
  assert.equal(
    sandboxFindings(expressRoute('import safeEval from "safe-eval";', 'safeEval("total * 2", req.body)')).length,
    1,
  );
});
