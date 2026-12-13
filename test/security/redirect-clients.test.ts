import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { agentRedirectClient } from '../../lib/security/redirect-clients.js';
import type { Node, SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const collectPhase5SecurityFindings = createAnalyzer([phase5Rules]);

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
  assert.deepEqual(redirectLines(source), [5, 6, 7, 10, 15, 17]);
});

test('ssrf-redirect-bypass reports static bracket ky calls', () => {
  const source = [
    "import ky from 'ky';",
    "app.get('/p', async (req, res) => {",
    '  const url = req.query.url;',
    "  await ky['get'](url);",
    "  await ky['post'](url, { redirect: 'manual' });",
    '});',
  ].join('\n');
  assert.deepEqual(redirectLines(source), [4]);
});

test('ssrf-redirect-bypass reports superagent requests held and awaited later or returned from async functions', () => {
  const source = [
    "import superagent from 'superagent';",
    'const LIMIT = 1_000;',
    'const NONE = 0;',
    "app.get('/p', async (req, res) => {",
    '  const url = req.query.url;',
    '  const pending = superagent.get(url);',
    '  await pending;',
    '  const later = superagent.get(url);',
    '  later.redirects(0);',
    '  await later;',
    '  const passed = superagent.get(url);',
    '  await send(passed);',
    '  await superagent.get(url).redirects(LIMIT);',
    '  await superagent.get(url).redirects(NONE);',
    '  await superagent.get(url).redirects(1_000);',
    '  async function proxy() {',
    '    return superagent.get(url);',
    '  }',
    '  const relay = async () => superagent.get(url);',
    '  function build() {',
    '    return superagent.get(url);',
    '  }',
    '  return [proxy, relay, build];',
    '});',
  ].join('\n');
  assert.deepEqual(redirectLines(source), [6, 13, 15, 17, 19]);
});

test('ssrf-redirect-bypass reports requests on superagent agents unless the agent turns redirects off', () => {
  const source = [
    "import superagent from 'superagent';",
    "app.get('/p', async (req, res) => {",
    '  const url = req.query.url;',
    '  await superagent.agent().get(url);',
    '  const agent = superagent.agent();',
    '  await agent.get(url);',
    '  const quiet = superagent.agent().redirects(0);',
    '  await quiet.get(url);',
    '  const later = superagent.agent();',
    '  later.redirects(0);',
    '  await later.get(url);',
    '  await superagent.agent().get(url).redirects(0);',
    '});',
  ].join('\n');
  assert.deepEqual(redirectLines(source), [4, 6]);
});

test('superagent redirect targets exclude agents with external or plugin defaults', () => {
  const source = [
    "import superagent from 'superagent';",
    'export const shared = superagent.agent();',
    "const plugin = (request) => request.set('User-Agent', 'preview');",
    'async function preview() {',
    '  const local = superagent.agent();',
    "  await local.get('https://example.test/status');",
    '  const configured = superagent.agent().use(plugin);',
    "  await configured.get('https://example.test/status');",
    '  const configuredLater = superagent.agent();',
    '  configuredLater.use(plugin);',
    "  await configuredLater.get('https://example.test/status');",
    "  await shared.get('https://example.test/status');",
    '}',
  ].join('\n');
  const actual = withProgram(source, {}, (program, sourceFile) => {
    const lines: number[] = [];
    const context = { checker: program.getTypeChecker() };
    const visit = (node: Node): void => {
      if (
        ts.isCallExpression(node) &&
        ts.isPropertyAccessExpression(node.expression) &&
        node.expression.name.text === 'get' &&
        agentRedirectClient(node, context)
      ) {
        lines.push(sourceFile.getLineAndCharacterOfPosition(node.getStart()).line + 1);
      }
      ts.forEachChild(node, visit);
    };
    visit(sourceFile);
    return lines;
  });
  assert.deepEqual(actual, [6]);
});
