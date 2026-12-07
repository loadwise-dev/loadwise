import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import { lint } from '../helpers.js';
import path from 'node:path';
import { attachSiteFixes, buildFix, loadBuilders } from '../../../lib/performance/site-fix.js';
import { loadSettings } from '../../../lib/shared/config.js';
import { tempProject } from '../../shared/temp-project.js';

const rule = 'llm-call-without-max-tokens';
const files = {
  'node_modules/openai/index.d.ts': `
    export interface Options { model: string; max_tokens?: number; max_completion_tokens?: number; max_output_tokens?: number }
    export class Completions { create(options: Options): Promise<{}>; parse(options: Options): Promise<{}>; stream(options: Options): {} }
    export class Responses { create(options: Options): Promise<{}>; parse(options: Options): Promise<{}>; stream(options: Options): {} }
    export default class OpenAI {
      constructor(options?: {});
      chat: { completions: Completions };
      beta: { chat: { completions: Completions } };
      responses: Responses;
    }`,
};
const header = "import OpenAI from 'openai';\ndeclare const client: OpenAI;\n";

test('reports OpenAI chat and responses calls without an output cap', () => {
  const findings = lint(
    header + ["client.chat.completions.create({ model: 'm' });", "client.responses.create({ model: 'm' });"].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [3, 4].map((line) => [rule, line]),
  );
});

test('reports parse and stream calls, including beta.chat.completions, and their capped forms stay quiet', () => {
  const findings = lint(
    header +
      [
        "client.chat.completions.parse({ model: 'm' });",
        "client.chat.completions.stream({ model: 'm' });",
        "client.beta.chat.completions.parse({ model: 'm' });",
        "client.responses.stream({ model: 'm' });",
        "client.responses.parse({ model: 'm' });",
        "client.chat.completions.stream({ model: 'm', max_completion_tokens: 10 });",
        "client.beta.chat.completions.parse({ model: 'm', max_tokens: 10 });",
        "client.responses.parse({ model: 'm', max_output_tokens: 10 });",
      ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [3, 4, 5, 6, 7].map((line) => [rule, line]),
  );
});

test('configured output-cap edits require review and use the installed SDK declaration', async (context) => {
  const source =
    header +
    [
      "client.chat.completions.create({ model: 'm' });",
      "client.responses.create({ /* feature model */ model: 'm' });",
      "client.responses.create({ ...{ model: 'm' } });",
      "client.responses.create({ model: 'm', max_output_tokens: null });",
      "client.responses.create({ model: 'm' /* keep this with model */ });",
      "client.responses.create(({ model: 'm' } satisfies { model: string }));",
    ].join('\n');
  const root = tempProject(context, { 'main.ts': source });
  await loadBuilders();
  const codeFixes = (declarations: typeof files) => {
    const { ruleOptions } = loadSettings({ directory: root });
    const findings = lint(source, declarations, { ruleOptions }).map((finding) => ({
      ...finding,
      file: path.join(root, 'main.ts'),
    }));
    attachSiteFixes(findings);
    return findings.filter(({ fix }) => fix);
  };
  assert.deepEqual(codeFixes(files), []);
  fs.writeFileSync(
    path.join(root, 'loadwise.config.json'),
    JSON.stringify({ rules: { [rule]: { level: 'warn', options: { maxOutputTokens: 123 } } } }),
  );
  const fixes = codeFixes(files);
  assert.deepEqual(
    fixes.map(({ line }) => line),
    [3, 4],
  );
  assert.ok(fixes.every(({ fix }) => fix?.requiresReview));
  assert.match(fixes[0].fix?.note ?? '', /max_completion_tokens to 123 tokens/);
  assert.match(fixes[0].fix?.changes[0].after ?? '', /max_completion_tokens: 123/);
  assert.match(fixes[1].fix?.changes[0].after ?? '', /max_output_tokens: 123/);
  assert.match(fixes[1].fix?.changes[0].after ?? '', /\/\* feature model \*\//);
  const legacy = {
    'node_modules/openai/index.d.ts': files['node_modules/openai/index.d.ts'].replace(
      'max_completion_tokens?: number;',
      '',
    ),
  };
  assert.deepEqual(
    codeFixes(legacy).map(({ line }) => line),
    [4],
  );
  const adapter = {
    'node_modules/openai/index.d.ts': files['node_modules/openai/index.d.ts'].replace(
      'create(options: Options): Promise<{}>',
      'create: import("application-adapter").Create',
    ),
    'node_modules/application-adapter/index.d.ts':
      'export interface Create { (options: { model: string; max_completion_tokens?: number }): Promise<unknown> }',
  };
  assert.deepEqual(
    codeFixes(adapter).map(({ line }) => line),
    [4],
  );
});

test('resource-budget builders avoid reading preview sources without an eligible budget', async () => {
  await loadBuilders();
  for (const ruleId of [rule, 'pool-without-connection-timeout']) {
    const finding = { ruleId, message: 'Fixture report', file: 'fixture.ts', line: 1, column: 1 };
    let reads = 0;
    const load = () => {
      reads++;
      return null;
    };
    assert.equal(buildFix(finding, load), undefined);
    assert.equal(reads, 0);
    assert.equal(
      buildFix(
        { ...finding, configuredTimeout: 3200, configuredOutputBudget: 100, outputCapKey: 'max_output_tokens' },
        load,
      ),
      undefined,
    );
    assert.equal(reads, 1);
  }
});

test('the output-cap preview targets the OpenAI call through a receiver factory', async (context) => {
  const source =
    header +
    [
      'declare function makeClient(options: { name: string }): OpenAI;',
      "makeClient({ name: 'test' }).responses.create({ model: 'm' });",
      'declare const wrapper: { responses: { create(options: { name: string }): OpenAI } };',
      "wrapper.responses.create({ name: 'test' }).responses.create({ model: 'm' });",
    ].join('\n');
  const root = tempProject(context, { 'main.ts': source });
  await loadBuilders();
  const findings = lint(source, files, { ruleOptions: () => ({ maxOutputTokens: 123 }) }).map((finding) => ({
    ...finding,
    file: path.join(root, 'main.ts'),
  }));
  attachSiteFixes(findings, { comments: false });

  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [4, 1],
      [6, 1],
    ],
  );
  assert.equal(findings[0].fix?.requiresReview, true);
  assert.match(
    findings[0].fix?.changes[0]?.after ?? '',
    /makeClient\(\{ name: 'test' \}\)\.responses\.create\(\{ model: 'm', max_output_tokens: 123 \}\)/,
  );
  assert.equal(findings[1].fix, undefined);
});

test('calls with a cap, unknown options or another receiver stay quiet', () => {
  assert.deepEqual(
    lint(
      header +
        [
          "client.chat.completions.create({ model: 'm', max_tokens: 10 });",
          "client.chat.completions.create({ model: 'm', max_completion_tokens: 10 });",
          "client.responses.create({ model: 'm', max_output_tokens: 10 });",
          'declare const shared: { model: string };',
          'client.responses.create(shared);',
          'client.responses.create({ ...shared });',
          'declare const other: { chat: { completions: { create(o: {}): void } } };',
          "other.chat.completions.create({ model: 'm' });",
        ].join('\n'),
      files,
    ),
    [],
  );
});

test('a cap set to undefined or null still reports, and the legacy completions resource stays quiet', () => {
  const legacyFiles = {
    'node_modules/openai/index.d.ts': files['node_modules/openai/index.d.ts'].replace(
      'responses: Responses;',
      'responses: Responses; completions: Completions;',
    ),
  };
  const findings = lint(
    header +
      [
        "client.chat.completions.create({ model: 'm', max_tokens: undefined });",
        "client.responses.create({ model: 'm', max_output_tokens: void 0 });",
        "client.responses.create({ model: 'm', max_output_tokens: null });",
        "client.completions.create({ model: 'm' });",
      ].join('\n'),
    legacyFiles,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [3, 4, 5].map((line) => [rule, line]),
  );
});

test('reads the call through parentheses, bracket members and a named default import', () => {
  const findings = lint(
    [
      "import { default as Client } from 'openai';",
      'declare const client: Client;',
      "client['chat']['completions']['create']({ model: 'm' });",
      "(client.responses).create({ model: 'm' });",
      "client.chat.completions['create']({ model: 'm', max_completion_tokens: 10 });",
    ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [3, 4].map((line) => [rule, line]),
  );
});

test('the last write decides: literal spreads, static computed keys and later unsets', () => {
  const findings = lint(
    header +
      [
        "client.responses.create({ ['model']: 'm' });",
        "client.responses.create({ ...{ model: 'm' } });",
        "client.responses.create({ model: 'm', max_output_tokens: 10, ...{ max_output_tokens: undefined } });",
        "client.responses.create({ model: 'm', ['max_output_tokens']: 10 });",
        "client.responses.create({ ...{ model: 'm', max_output_tokens: 10 } });",
        "client.responses.create({ model: 'm', max_output_tokens: undefined, ...{ max_output_tokens: 10 } });",
      ].join('\n'),
    files,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [3, 4, 5].map((line) => [rule, line]),
  );
});

test('a shadowed undefined, a zero cap, dynamic keys and opaque spreads stay quiet', () => {
  assert.deepEqual(
    lint(
      header +
        [
          'declare const key: string, shared: { model: string };',
          'function send(undefined: number) {',
          "  client.responses.create({ model: 'm', max_output_tokens: undefined });",
          '}',
          "client.responses.create({ model: 'm', max_output_tokens: 0 });",
          "client.responses.create({ model: 'm', [key]: 10 });",
          "client.responses.create({ model: 'm', max_output_tokens: undefined, [key]: 10 });",
          'client.responses.create({ ...shared, max_output_tokens: 10 });',
          'declare const other: { chat: { completions: { create(o: {}): void } } };',
          "other['chat']['completions']['create']({ model: 'm' });",
        ].join('\n'),
      files,
    ),
    [],
  );
});

test('getters can set a cap before a literal spread copies it', () => {
  const spread = [
    '{',
    '  get model() {',
    "    Object.defineProperty(this, 'max_output_tokens', { value: 10 });",
    "    return 'm';",
    '  },',
    '  max_output_tokens: undefined,',
    '}',
  ].join('\n');
  assert.deepEqual(
    lint(
      header + `client.responses.create({ ...${spread} });\nclient.responses.create({ ...{ ...${spread} } });`,
      files,
    ),
    [],
  );
});
