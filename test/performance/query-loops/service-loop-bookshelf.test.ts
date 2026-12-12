import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { tempProject } from '../../shared/temp-project.js';

const manifest = JSON.stringify({ dependencies: { bookshelf: '^1.2.0' } });
const source = `module.exports = class Invoices {
  #entries;
  #customers;
  /**
   * @param {object} models
   * @param {object} models.Invoice Bookshelf Model
   * @param {object} models.Customer - Bookshelf Model
   */
  constructor(models) {
    this.#entries = models.Invoice;
    this.#customers = models.Customer;
  }
  async getAll(options) {
    const invoices = await this.#entries.findAll(options);
    for (const row of invoices.models) {
      const customer = await this.#customers.findOne({ id: row.get('customer_id') });
      await this.#customers.findOne({ id: options.customerId });
      await this.#customers.findOne({ id: row.get('customer_id'), ...options });
      this.#customers.findOne({ id: row.get('customer_id') });
      if (options.alt) {
        const row = options.fallback;
        await this.#customers.findOne({ id: row.get('customer_id') });
      }
    }
  }
}`;

function scanFile(file: string) {
  const program = ts.createProgram([file], {
    allowJs: true,
    target: ts.ScriptTarget.ES2022,
    noLib: true,
    types: [],
    jsDocParsingMode: ts.JSDocParsingMode.ParseForTypeErrors,
  });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  return () => analyzeFile(program, parsed).filter(({ ruleId }) => ruleId === 'service-query-in-loop');
}

test('a documented Bookshelf model reads by a field of each fetched row only in a package using Bookshelf', (context) => {
  const root = tempProject(context, { 'package.json': manifest, 'src/invoices.js': source });
  const scan = scanFile(path.join(root, 'src/invoices.js'));
  const findings = scan();
  assert.deepEqual(
    findings.map(({ line }) => line),
    [16],
  );
  assert.match(findings[0].message, /Bookshelf/);
  assert.equal(findings[0].contextualReason, undefined);
  assert.equal(findings[0].fix, undefined);
  const inspected = path.join(root, 'src/inspected.js');
  fs.writeFileSync(inspected, source.replace('for (const row', 'const count = invoices.models.length; for (const row'));
  assert.equal(scanFile(inspected)().length, 1);
  const inner = path.join(root, 'src/package.json');
  fs.writeFileSync(inner, '{');
  assert.deepEqual(scan(), []);
  fs.writeFileSync(inner, JSON.stringify({ devDependencies: { bookshelf: '1.2.0' } }));
  assert.deepEqual(scan(), []);
  fs.writeFileSync(inner, manifest);
  assert.equal(scan().length, 1);
});

test('a dependency alone, an unrelated model, in-memory collections and overwritten receivers stay quiet', (context) => {
  const root = tempProject(context, { 'package.json': manifest });
  const file = path.join(root, 'invoices.js');
  for (const [from, to] of [
    ['/**', '/*'],
    ['*/', '*/ /* unrelated */'],
    ['models.Customer - Bookshelf Model', 'models.Customer - Local cache'],
    ['models.Invoice Bookshelf Model', 'models.Invoices Bookshelf Model'],
    ['this.#customers = models.Customer', 'this.#customers = models.Local'],
    ['this.#entries =', 'models.Customer = {}; this.#entries ='],
    ['this.#entries =', 'const alias = models; alias.Customer = {}; this.#entries ='],
    ['this.#customers = models.Customer', 'this.#customers = {}; this.#customers = models.Customer'],
    ['const invoices =', 'this.#customers.findOne = options.lookup; const invoices ='],
    ['await this.#entries.findAll(options)', 'options.rows'],
    ['for (const row', 'invoices.models = options.rows; for (const row'],
    ['for (const row', 'invoices.models.splice(1); for (const row'],
    ['for (const row', "invoices['models']['splice'](1); for (const row"],
    ['for (const row', 'const rows = invoices.models; rows.splice(1); for (const row'],
    ['invoices.models', 'invoices.models.slice(0, 1)'],
    ["{ id: row.get('customer_id') }", "{ __proto__: row.get('customer_id') }"],
  ]) {
    fs.writeFileSync(file, source.replace(from, to));
    assert.deepEqual(scanFile(file)(), [], to);
  }
});
