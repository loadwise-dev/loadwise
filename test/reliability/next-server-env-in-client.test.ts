import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { checkReactBugs } from '../../lib/reliability/react-bugs.js';
import { withProgram } from '../performance/helpers.js';
import { tempProject } from '../shared/temp-project.js';
import { options, ruleIds } from './react-bugs-fixtures.js';

test('next-server-env-in-client reports server variables in a use client file only', () => {
  const read = (directive: string, expression: string) => `${directive}\nexport const value = ${expression};`;
  assert.deepEqual(ruleIds(read("'use client';", 'process.env.DATABASE_URL'), 'client.ts'), [
    'next-server-env-in-client',
  ]);
  assert.deepEqual(ruleIds(read("'use client';", "process.env['API_SECRET']"), 'client.ts'), [
    'next-server-env-in-client',
  ]);
  assert.deepEqual(ruleIds(read("'use client';", 'process.env.NEXT_PUBLIC_URL'), 'client.ts'), []);
  assert.deepEqual(ruleIds(read("'use client';", 'process.env.NODE_ENV'), 'client.ts'), []);
  assert.deepEqual(ruleIds(read('', 'process.env.DATABASE_URL'), 'server.ts'), []);
  assert.deepEqual(
    ruleIds(
      "'use client';\nexport const value = typeof window === 'undefined' ? process.env.DATABASE_URL : undefined;",
      'client.ts',
    ),
    [],
  );
});

test('next-server-env-in-client follows the guard branch, computed keys and destructuring', () => {
  const client = (expression: string) => `'use client';\nexport const value = ${expression};`;
  const flagged = ['next-server-env-in-client'];
  const serverFirst = "typeof window === 'undefined'";
  const browserFirst = "typeof window !== 'undefined'";
  assert.deepEqual(ruleIds(client(`${serverFirst} ? undefined : process.env.API_SECRET`), 'client.ts'), flagged);
  assert.deepEqual(ruleIds(client(`${browserFirst} ? process.env.API_SECRET : undefined`), 'client.ts'), flagged);
  assert.deepEqual(ruleIds(client(`${browserFirst} ? undefined : process.env.API_SECRET`), 'client.ts'), []);
  assert.deepEqual(ruleIds(client('process.env[String(Math.random())]'), 'client.ts'), flagged);
  assert.deepEqual(ruleIds("'use client';\nconst { API_SECRET } = process.env;\nexport {};", 'client.ts'), flagged);
  assert.deepEqual(ruleIds("'use client';\nconst { NEXT_PUBLIC_URL } = process.env;\nexport {};", 'client.ts'), []);
});

test('next-server-env-in-client recognizes equivalent static access to the global environment', () => {
  const client = (expression: string) => `'use client';\nexport const value = ${expression};`;
  assert.deepEqual(ruleIds(client('process?.env.API_SECRET'), 'client.ts'), ['next-server-env-in-client']);
  assert.deepEqual(ruleIds(client('process.env?.API_SECRET'), 'client.ts'), ['next-server-env-in-client']);
  assert.deepEqual(ruleIds(client('process . env.API_SECRET'), 'client.ts'), ['next-server-env-in-client']);
  assert.deepEqual(ruleIds(client("process['env'].API_SECRET"), 'client.ts'), ['next-server-env-in-client']);
  assert.deepEqual(
    ruleIds(client("typeof window === 'undefined' ? process?.env.API_SECRET : undefined"), 'client.ts'),
    [],
  );
  assert.deepEqual(
    ruleIds(
      "'use client';\nexport function read(process: { env: { API_SECRET: string } }) { return process['env'].API_SECRET; }",
      'client.ts',
    ),
    [],
  );
});

test('next-server-env-in-client follows short-circuit server guards', () => {
  const reads = (expression: string) => ruleIds(`'use client';\nexport const value = ${expression};`, 'client.ts');
  const server = "typeof window === 'undefined'";
  const browser = "typeof window !== 'undefined'";
  const env = "process['env'].API_SECRET";
  const flagged = ['next-server-env-in-client'];
  assert.deepEqual(reads(`${server} && ${env}`), []);
  assert.deepEqual(reads(`${browser} || ${env}`), []);
  assert.deepEqual(reads(`${browser} && ${env}`), flagged);
  assert.deepEqual(reads(`${server} || ${env}`), flagged);
  assert.deepEqual(reads(`${env} && ${server}`), flagged);
});

test('next-server-env-in-client never tells developers to pass the raw value to a Client Component', () => {
  const sourceText = "'use client';\nexport const value = process.env.DATABASE_URL;";
  const messages = withProgram(
    'export {};',
    { 'client.ts': sourceText },
    (program) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program.getSourceFiles().find((file) => file.fileName.endsWith('client.ts'));
      assert.ok(sourceFile);
      return checkReactBugs(sourceFile, 'client.ts', program.getTypeChecker()).map(({ message }) => message);
    },
    options,
  );
  assert.equal(messages.length, 1);
  assert.match(messages[0] ?? '', /non-sensitive derived value/);
  assert.doesNotMatch(messages[0] ?? '', /pass it down/);
});

test('next-server-env-in-client ignores a local binding named process', () => {
  const local = `'use client';\nexport function read(process: { env: { locale: string } }) { return process.env.locale; }`;
  assert.deepEqual(ruleIds(local, 'client.ts'), []);
});

test('next-server-env-in-client ignores a typeof guard on a local window binding', () => {
  const guarded = (parameter: string) =>
    `'use client';\nexport function read(${parameter}) { return typeof window === 'undefined' ? process.env.DATABASE_URL : ''; }`;
  assert.deepEqual(ruleIds(guarded(''), 'client.ts'), []);
  assert.deepEqual(ruleIds(guarded('window?: object'), 'client.ts'), ['next-server-env-in-client']);
});

test('next-server-env-in-client sees a typeof window guard through type assertions', () => {
  const reports = (expression: string) =>
    ruleIds(`'use client';\nexport const value = ${expression} ? process.env.DATABASE_URL : '';`, 'client.ts');
  for (const guard of [
    "(typeof window as string) === 'undefined'",
    "typeof window! === 'undefined'",
    "typeof (window as unknown) === ('undefined' as const)",
    "(typeof window === 'undefined') as boolean",
  ])
    assert.deepEqual(reports(guard), [], guard);
  assert.deepEqual(reports("(typeof window as string) !== 'undefined'"), ['next-server-env-in-client']);
});

test('next-server-env-in-client does not trust an asserted isServer flag by name', () => {
  const reports = (guard: string) =>
    ruleIds(
      `'use client';\nconst isServer = true;\nexport const value = ${guard} ? process.env.DATABASE_URL : '';`,
      'client.ts',
    );
  assert.deepEqual(reports('isServer'), []);
  assert.deepEqual(reports('(isServer)'), []);
  assert.deepEqual(reports('(isServer as boolean)'), ['next-server-env-in-client']);
  assert.deepEqual(reports('isServer!'), ['next-server-env-in-client']);
  assert.deepEqual(reports('!((!isServer) as boolean)'), ['next-server-env-in-client']);
});

const nextClientFixture = `'use client';
const available = process.env.apiUrl;
const missing = process.env.missing;
const maybe = process.env.maybe;
const secret = process.env.apiSecret;
const indirectSecret = process.env.looksPublic;
const reserved = process.env.NODE_REDIRECT;
const bracket = process.env['apiUrl'];
const { apiUrl } = process.env;
`;

function nextFixtureLines(root: string, file = 'src/client.ts') {
  const absolute = path.join(root, file);
  const program = ts.createProgram([absolute], { noLib: true, types: [] });
  const sourceFile = program.getSourceFile(absolute);
  assert.ok(sourceFile);
  return checkReactBugs(sourceFile, file, program.getTypeChecker()).map(({ line }) => line);
}

test('next-server-env-in-client trusts only configured nonsecret dot reads in its own package', (context) => {
  const root = tempProject(context, {
    'src/client.ts': nextClientFixture,
    'nested/package.json': '{}',
    'nested/src/client.ts': nextClientFixture,
    'next.config.js': `module.exports = {
      env: {
        apiUrl: '',
        maybe: process.env.MAYBE,
        apiSecret: 'placeholder',
        looksPublic: process.env.PRIVATE_KEY || '',
        NODE_REDIRECT: '/',
      },
    };`,
  });
  assert.deepEqual(nextFixtureLines(root), [3, 4, 5, 6, 7, 8, 9]);
  assert.deepEqual(nextFixtureLines(root, 'nested/src/client.ts'), [2, 3, 4, 5, 6, 7, 8, 9]);
  fs.writeFileSync(path.join(root, 'next.config.js'), 'module.exports = { env: { apiUrl: undefined } };');
  assert.deepEqual(nextFixtureLines(root), [2, 3, 4, 5, 6, 7, 8, 9]);
});

test('next-server-env-in-client follows exact next-intl config wrapping but no unknown wrapper', (context) => {
  const root = tempProject(context, {
    'src/client.ts': "'use client';\nconst endpoint = process.env.apiUrl;",
    'next.config.ts': `
      import createNextIntlPlugin from 'next-intl/plugin';
      const withIntl = createNextIntlPlugin();
      const apiUrl = process.env.API_URL || '';
      export default withIntl({ env: { apiUrl } });`,
  });
  assert.deepEqual(nextFixtureLines(root), []);
  fs.writeFileSync(
    path.join(root, 'next.config.ts'),
    "import custom from './custom.js'; export default custom({ env: { apiUrl: '' } });",
  );
  assert.deepEqual(nextFixtureLines(root), [2]);
  fs.writeFileSync(path.join(root, 'next.config.ts'), "const config = { env: { apiUrl: '' } }; export default config;");
  assert.deepEqual(nextFixtureLines(root), []);
  fs.writeFileSync(path.join(root, 'next.config.ts'), "export default { env: { apiUrl: '', ...unknown } };");
  assert.deepEqual(nextFixtureLines(root), [2]);
});
