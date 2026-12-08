import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { checkClientEnvUnavailable } from '../../lib/reliability/client-env-unavailable.js';
import { tempProject } from '../shared/temp-project.js';

type CleanupContext = Parameters<typeof tempProject>[0];

const vite = JSON.stringify({ devDependencies: { vite: '^6.0.0' } });
const expo = JSON.stringify({ dependencies: { expo: '^53.0.0', 'react-native': '0.79.0' } });
const processDeclaration = 'declare const process: { env: Record<string, string | undefined> };\n';
const metaDeclaration = 'interface ImportMeta { readonly env: Record<string, string | undefined> }\n';

function ruleIdsIn(context: CleanupContext, files: Record<string, string>, fileName: string): string[] {
  const root = tempProject(context, files);
  const sourcePath = path.join(root, fileName);
  const program = ts.createProgram([sourcePath], {
    module: ts.ModuleKind.ESNext,
    target: ts.ScriptTarget.ES2022,
    types: [],
    noEmit: true,
    noResolve: true,
  });
  const sourceFile = program.getSourceFile(sourcePath);
  assert.ok(sourceFile);
  return checkClientEnvUnavailable(sourceFile, fileName, program.getTypeChecker()).map(({ ruleId }) => ruleId);
}

function viteRead(
  context: CleanupContext,
  source: string,
  extra: Record<string, string> = {},
  fileName = 'src/api.ts',
) {
  return ruleIdsIn(context, { 'package.json': vite, [fileName]: metaDeclaration + source, ...extra }, fileName);
}

function expoRead(
  context: CleanupContext,
  source: string,
  extra: Record<string, string> = {},
  fileName = 'app/index.tsx',
) {
  const header = "import { Text } from 'react-native';\n" + processDeclaration;
  return ruleIdsIn(context, { 'package.json': expo, [fileName]: header + source, ...extra }, fileName);
}

test('vite-env-missing-prefix reports import.meta.env names Vite never publishes', (context) => {
  const flagged = ['vite-env-missing-prefix'];
  assert.deepEqual(viteRead(context, 'export const url = import.meta.env.API_URL;'), flagged);
  assert.deepEqual(viteRead(context, "export const url = import.meta.env['API_URL'];"), flagged);
  assert.deepEqual(viteRead(context, 'const { API_URL } = import.meta.env;\nexport { API_URL };'), flagged);
  assert.deepEqual(viteRead(context, 'export const env = import.meta.env.NODE_ENV;'), flagged);
});

test('vite-env-missing-prefix keeps prefixed names, built-ins and writes quiet', (context) => {
  const sources = [
    'export const url = import.meta.env.VITE_API_URL;',
    'export const flags = [import.meta.env.MODE, import.meta.env.DEV, import.meta.env.PROD, import.meta.env.SSR];',
    'export const base = import.meta.env.BASE_URL;',
    'export const testing = import.meta.env.VITEST;',
    'import.meta.env.API_URL = "x";',
  ];
  for (const source of sources) assert.deepEqual(viteRead(context, source), [], source);
});

test('vite-env-missing-prefix reads envPrefix and define from vite.config', (context) => {
  const read = 'export const value = import.meta.env.TAURI_ENV_PLATFORM;';
  const tauri = "export default { envPrefix: ['VITE_', 'TAURI_ENV_*'] };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': tauri }), []);
  const custom = "export default { envPrefix: 'APP_' };";
  assert.deepEqual(
    viteRead(context, 'export const url = import.meta.env.VITE_API_URL;', { 'vite.config.ts': custom }),
    ['vite-env-missing-prefix'],
  );
  const computed = 'const prefixes = ["APP_"];\nexport default { envPrefix: prefixes };';
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': computed }), []);
  const define = "export default { define: { 'import.meta.env.TAURI_ENV_PLATFORM': '\"web\"' } };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': define }), []);
});

test('vite-env-missing-prefix stays quiet where Vite does not decide import.meta.env', (context) => {
  const read = metaDeclaration + 'export const url = import.meta.env.API_URL;';
  const project = (manifest: object) =>
    ruleIdsIn(context, { 'package.json': JSON.stringify(manifest), 'src/api.ts': read }, 'src/api.ts');
  assert.deepEqual(project({ dependencies: { astro: '^5.0.0', vite: '^6.0.0' } }), []);
  assert.deepEqual(project({ dependencies: { nuxt: '^4.0.0', vite: '^6.0.0' } }), []);
  assert.deepEqual(project({ devDependencies: { vite: '^6.0.0', 'vite-plugin-environment': '^1.1.3' } }), []);
  assert.deepEqual(project({ dependencies: { react: '^19.0.0' } }), []);
  assert.deepEqual(viteRead(context, 'export const url = import.meta.env.API_URL;', {}, 'src/api.test.ts'), []);
});

test('expo-env-missing-prefix reports process.env names Expo does not inline into the app', (context) => {
  const flagged = ['expo-env-missing-prefix'];
  assert.deepEqual(expoRead(context, 'export const url = process.env.API_URL;'), flagged);
  assert.deepEqual(expoRead(context, "export const url = process.env['API_URL'];"), flagged);
  assert.deepEqual(expoRead(context, 'const { STRIPE_KEY } = process.env;\nexport { STRIPE_KEY };'), flagged);
});

test('expo-env-missing-prefix keeps public names, built-ins and server files quiet', (context) => {
  const quiet = [
    'export const url = process.env.EXPO_PUBLIC_API_URL;',
    'export const os = process.env.EXPO_OS;',
    'export const mode = process.env.NODE_ENV;',
  ];
  for (const source of quiet) assert.deepEqual(expoRead(context, source), [], source);
  const read = 'export const key = process.env.STRIPE_SECRET_KEY;';
  assert.deepEqual(expoRead(context, read, {}, 'app/pay+api.ts'), []);
  assert.deepEqual(expoRead(context, read, {}, 'app.config.ts'), []);
  assert.deepEqual(expoRead(context, read, {}, 'app/index.test.tsx'), []);
  assert.deepEqual(expoRead(context, `'use server';\n${read}`), []);
});

test('expo-env-missing-prefix needs an Expo app file in an Expo project without an env plugin', (context) => {
  const read = processDeclaration + 'export const url = process.env.API_URL;';
  const imports = "import { Text } from 'react-native';\n";
  const typeOnly = "import type { ExpoConfig } from 'expo/config';\n";
  const file = 'src/api.ts';
  assert.deepEqual(ruleIdsIn(context, { 'package.json': expo, [file]: read }, file), []);
  assert.deepEqual(ruleIdsIn(context, { 'package.json': expo, [file]: typeOnly + read }, file), []);
  const reactOnly = JSON.stringify({ dependencies: { 'react-native': '0.79.0' } });
  assert.deepEqual(ruleIdsIn(context, { 'package.json': reactOnly, [file]: imports + read }, file), []);
  const babel = "module.exports = { plugins: ['transform-inline-environment-variables'] };";
  assert.deepEqual(
    ruleIdsIn(context, { 'package.json': expo, 'babel.config.js': babel, [file]: imports + read }, file),
    [],
  );
});

test('vite-env-missing-prefix reads quoted envPrefix keys and stays quiet when the prefix is uncertain', (context) => {
  const read = 'export const url = import.meta.env.APP_URL;';
  const quoted = 'export default { "envPrefix": "APP_" };';
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': quoted }), []);
  const twice = "const unrelated = { envPrefix: 'OTHER_' };\nexport default { envPrefix: 'APP_' };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': twice }), []);
  const shorthand = "const envPrefix = 'APP_';\nexport default { envPrefix };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': shorthand }), []);
  assert.deepEqual(viteRead(context, 'export const url = import.meta.env.API_URL;', { 'vite.config.ts': quoted }), [
    'vite-env-missing-prefix',
  ]);
});

test('expo-env-missing-prefix reads every Babel config file Expo loads', (context) => {
  const babel = JSON.stringify({ plugins: ['transform-inline-environment-variables'] });
  for (const name of ['.babelrc.json', 'babel.config.json'])
    assert.deepEqual(expoRead(context, 'export const url = process.env.API_URL;', { [name]: babel }), [], name);
});
