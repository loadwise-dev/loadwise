import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { collectPhase5SecurityFindings } from '../../lib/security/phase5-rules.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

function redirectLines(source: string) {
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectPhase5SecurityFindings(program, sourceFile)
      .filter((finding) => finding.ruleId === 'ssrf-redirect-bypass')
      .map(({ line }) => line),
  );
}

test('ssrf-redirect-bypass reports ky requests unless redirect is manual or error', () => {
  const source = [
    "import ky from 'ky';",
    "app.get('/p', async (req, res) => {",
    '  const url = req.query.url;',
    '  await ky(url);',
    '  await ky.get(url, { timeout: 5000 });',
    "  await ky(url, { redirect: 'manual' });",
    "  await ky.post(url, { redirect: 'error', json: {} });",
    "  const options = { redirect: 'manual' } as const;",
    '  await ky.get(url, options);',
    "  await ky('https://example.com/status');",
    '});',
  ].join('\n');
  assert.deepEqual(redirectLines(source), [4, 5]);
});

test('ssrf-redirect-bypass reports sent superagent requests unless .redirects(0) is chained', () => {
  const source = [
    "import superagent from 'superagent';",
    "import request from 'superagent';",
    "app.get('/p', async (req, res) => {",
    '  const url = req.query.url;',
    '  await superagent.get(url);',
    '  request.get(url).end(() => {});',
    '  await superagent.get(url).redirects(3);',
    '  await superagent.get(url).redirects(0);',
    '  await superagent.get(url).timeout(5000).redirects(0);',
    '  await superagent.get(url).redirects(limit);',
    '  const pending = superagent.get(url);',
    "  await superagent.get('https://example.com/status');",
    '  const later = superagent.get(url).redirects(3);',
    '  await superagent.head(url);',
    '  await superagent.head(url).redirects(2);',
    '  await superagent.get(url).redirects(3).redirects(0);',
    '  await superagent.get(url).redirects(0).redirects(3);',
    '});',
  ].join('\n');
  assert.deepEqual(redirectLines(source), [5, 6, 7, 15, 17]);
});
