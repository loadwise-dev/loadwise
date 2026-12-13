import assert from 'node:assert/strict';
import test from 'node:test';
import { withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { findSourceFile } from '../../types/source-files.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';

function ruleLines(fileName: string, source: string, ruleId: string): number[] {
  return withProgram('export {};', { [fileName]: source }, (program: ProgramAdapter) => {
    const sourceFile = findSourceFile(program, (candidate) => candidate.fileName.endsWith(fileName));
    return analyzeFile(program, sourceFile)
      .filter((finding) => finding.ruleId === ruleId)
      .map((finding) => finding.line ?? 0);
  });
}

test('a var or let require that is never reassigned names the built-in module', () => {
  const source = [
    "var fs = require('fs');",
    "let { statSync } = require('node:fs');",
    "var reassigned = require('fs');",
    'reassigned = { readFileSync() {} };',
    'module.exports = async function page(req, res) {',
    "  res.send(fs.readFileSync('page.html', 'utf8'));",
    "  statSync('page.html');",
    "  reassigned.readFileSync('page.html');",
    '};',
  ].join('\n');
  assert.deepEqual(ruleLines('src/page.js', source, 'node-sync-fs-in-async'), [6, 7]);
});

test('an untyped CommonJS require of bcrypt is recognized as the package', () => {
  const source = [
    "const bcrypt = require('bcrypt');",
    "var { hashSync } = require('bcryptjs');",
    'module.exports = async function signup(req, res) {',
    '  res.json({ hash: bcrypt.hashSync(req.body.password, 10), other: hashSync(req.body.password, 10) });',
    '};',
  ].join('\n');
  assert.deepEqual(ruleLines('src/signup.js', source, 'password-hash-sync-in-async'), [4, 4]);
});

test('an untyped CommonJS require of mongoose enables the lean check', () => {
  const read = [
    "const User = mongoose.model('User', new mongoose.Schema({ name: String }));",
    'module.exports = async function listUsers() {',
    '  return await User.find({ active: true });',
    '};',
  ].join('\n');
  assert.deepEqual(
    ruleLines('src/users.js', `const mongoose = require('mongoose');\n${read}`, 'mongoose-missing-lean'),
    [4],
  );
  assert.deepEqual(
    ruleLines('src/users.js', `const mongoose = require('./mongoose');\n${read}`, 'mongoose-missing-lean'),
    [],
  );
});
