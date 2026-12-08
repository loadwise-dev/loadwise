// A spreadsheet-style formula service that evaluates user-supplied expressions.
import express from 'express';
import vm from 'node:vm';
import safeEval from 'safe-eval';
import notevil from 'notevil';
import evaluate from 'static-eval';
import { parse } from 'esprima';

const app = express();
app.use(express.json());

const TAX_FORMULA = 'price * 1.14';

app.post('/formulas/vm', (req, res) => {
  res.json({ value: vm.runInNewContext(req.body.formula, { price: 10 }) }); // expect: vm-sandbox-escape
});

app.get('/formulas/vm/default', (_req, res) => {
  res.json({ value: vm.runInNewContext('2 * 21') }); // clean: vm-sandbox-escape
});

app.post('/formulas/safe-eval', (req, res) => {
  res.json({ value: safeEval(req.body.formula, { price: 10 }) }); // expect: vm-sandbox-escape
});

app.get('/formulas/tax', (_req, res) => {
  res.json({ value: safeEval(TAX_FORMULA, { price: 10 }) }); // clean: vm-sandbox-escape
});

app.post('/formulas/notevil', (req, res) => {
  res.json({ value: notevil(String(req.query.formula), { price: 10 }) }); // expect: vm-sandbox-escape
});

app.get('/formulas/notevil/default', (_req, res) => {
  res.json({ value: notevil('1 + 2 + 3') }); // clean: vm-sandbox-escape
});

app.post('/formulas/static-eval', (req, res) => {
  const ast = parse(req.body.formula).body[0].expression;
  res.json({ value: evaluate(ast, { price: 10 }) }); // expect: vm-sandbox-escape
});

// Build-time constant folding over source this project owns.
export function foldConstant(source: string) {
  return evaluate(parse(source).body[0].expression); // clean: vm-sandbox-escape
}

export default app;
