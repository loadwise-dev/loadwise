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

test('unknown build configuration does not imply the default environment policy', (context) => {
  const oversized = ' '.repeat(256 * 1024 + 1);
  assert.deepEqual(
    viteRead(context, 'export const url = import.meta.env.API_URL;', { 'vite.config.ts': oversized }),
    [],
  );
  assert.deepEqual(expoRead(context, 'export const url = process.env.API_URL;', { 'babel.config.js': oversized }), []);
});

test('only a workspace containing the app can supply a shared environment config', (context) => {
  const root = JSON.stringify({ workspaces: ['apps/*'] });
  const files = {
    'package.json': root,
    'apps/web/package.json': vite,
    'apps/mobile/package.json': expo,
    'vite.config.ts': "export default { envPrefix: 'APP_' };",
    'babel.config.js': "module.exports = { plugins: ['transform-inline-environment-variables'] };",
  };
  const read = 'export const url = import.meta.env.APP_URL;';
  assert.deepEqual(viteRead(context, read, files, 'apps/web/src/index.ts'), []);
  assert.deepEqual(viteRead(context, read.replace('APP_URL', 'VITE_URL'), files, 'apps/web/src/index.ts'), []);
  assert.deepEqual(
    expoRead(context, 'export const url = process.env.API_URL;', files, 'apps/mobile/app/index.tsx'),
    [],
  );
  assert.deepEqual(viteRead(context, read, { ...files, 'package.json': '{}' }, 'apps/web/src/index.ts'), [
    'vite-env-missing-prefix',
  ]);
});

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

test('expo-env-missing-prefix leaves definite public and custom fallbacks quiet', (context) => {
  const binding = (name: string, fallback: string) =>
    `const { ${name}: value = ${fallback} } = process.env; export { value };`;
  for (const name of ['EXPO_PUBLIC_API_URL', 'EXPO_FEATURE_FLAG']) {
    for (const fallback of [`'https://example.test'`, '0', 'false', '""', 'null', '({})']) {
      assert.deepEqual(expoRead(context, binding(name, fallback)), [], `${name} with ${fallback}`);
    }
    for (const fallback of ['undefined', 'void 0', 'readFallback()']) {
      assert.deepEqual(
        expoRead(context, binding(name, fallback)),
        ['expo-env-missing-prefix'],
        `${name} with ${fallback}`,
      );
    }
  }
});

test('expo-env-missing-prefix recognizes signed numeric fallbacks', (context) => {
  for (const fallback of ['-1', '+1', '-(1)']) {
    const binding = `const { EXPO_PUBLIC_PORT = ${fallback} } = process.env; export { EXPO_PUBLIC_PORT };`;
    assert.deepEqual(expoRead(context, binding), [], fallback);
  }
});

test('expo-env-missing-prefix reads every Babel config file Expo loads', (context) => {
  const babel = JSON.stringify({ plugins: ['transform-inline-environment-variables'] });
  for (const name of ['.babelrc.json', 'babel.config.json'])
    assert.deepEqual(expoRead(context, 'export const url = process.env.API_URL;', { [name]: babel }), [], name);
});

test('vite-env-missing-prefix allows tool names only when the tool is installed', (context) => {
  const tools = [
    ['LEGACY', '@vitejs/plugin-legacy'],
    ['VITEST', 'vitest'],
    ['VITEST_POOL_ID', 'vitest'],
    ['STORYBOOK_THEME', '@storybook/react-vite'],
  ];
  for (const [name, tool] of tools) {
    const source = `export const value = import.meta.env.${name};`;
    assert.deepEqual(viteRead(context, source), ['vite-env-missing-prefix'], name);
    const manifest = JSON.stringify({ devDependencies: { vite: '^6.0.0', [tool]: '*' } });
    const files = { 'package.json': manifest, 'src/api.ts': metaDeclaration + source };
    assert.deepEqual(ruleIdsIn(context, files, 'src/api.ts'), [], name);
  }
});

test('vite-env-missing-prefix reads vite.config.cts and only the top-level envPrefix', (context) => {
  const read = 'export const url = import.meta.env.APP_URL;';
  assert.deepEqual(viteRead(context, read, { 'vite.config.cts': "export default { envPrefix: 'APP_' };" }), []);
  const plugin = "export default { envPrefix: 'APP_', plugins: [inject({ envPrefix: 'OTHER_' })] };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': plugin }), []);
  const nested =
    "import { defineConfig } from 'vite'; export default defineConfig({ envPrefix: 'APP_', server: { proxy: { envPrefix: 'X_' } } });";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': nested }), []);
  assert.deepEqual(viteRead(context, read.replace('APP_URL', 'X_URL'), { 'vite.config.ts': nested }), [
    'vite-env-missing-prefix',
  ]);
  const pluginOnly = "export default { plugins: [inject({ envPrefix: 'APP_' })] };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': pluginOnly }), ['vite-env-missing-prefix']);
});

test('vite-env-missing-prefix reads a property exported from a local config object', (context) => {
  const read = 'export const url = import.meta.env.APP_URL;';
  const config = "const configs = { app: { envPrefix: 'APP_', plugins: [inject({ envPrefix: 'PLUGIN_' })] } };";
  for (const exported of ['configs.app', "configs['app']", 'defineConfig(configs.app)', 'defineVite(configs.app)']) {
    const files = {
      'vite.config.ts': `import { defineConfig, defineConfig as defineVite } from 'vite'; ${config} export default ${exported};`,
    };
    assert.deepEqual(viteRead(context, read, files), []);
    assert.deepEqual(viteRead(context, read.replace('APP_URL', 'PLUGIN_URL'), files), ['vite-env-missing-prefix']);
  }

  const namespaced = `import * as vite from 'vite'; ${config} export default vite.defineConfig(configs.app);`;
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': namespaced }), []);
  assert.deepEqual(viteRead(context, read.replace('APP_URL', 'PLUGIN_URL'), { 'vite.config.ts': namespaced }), [
    'vite-env-missing-prefix',
  ]);

  const ambiguous = `${config} configure(configs); export default configs.app;`;
  assert.deepEqual(viteRead(context, read.replace('APP_URL', 'OTHER_URL'), { 'vite.config.ts': ambiguous }), []);
});

test('vite-env-missing-prefix trusts define keys, not other config text', (context) => {
  const read = 'export const url = import.meta.env.API_URL;';
  const mentioned = 'const API_URL = process.env.API_URL;\nexport default { server: { origin: API_URL } };';
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': mentioned }), ['vite-env-missing-prefix']);
  const defined = "export default { define: { 'import.meta.env.API_URL': JSON.stringify('/api') } };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': defined }), []);
  const computed = 'export default { define: { ...defines } };';
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': computed }), []);
  const whole = "export default { define: { 'import.meta.env': {} } };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': whole }), []);
  const unrelated = 'export default { define: { __APP_VERSION__: \'"1.0"\' } };';
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': unrelated }), ['vite-env-missing-prefix']);
  const similarlyNamed = "export default { define: { 'import.meta.environment': {} } };";
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': similarlyNamed }), ['vite-env-missing-prefix']);
});

test('vite-env-missing-prefix reads settings from the exported object instead of unrelated helpers', (context) => {
  const config = `const helper = () => ({ envPrefix: 'OTHER_' });
    export default { envPrefix: 'APP_', server: { define: { 'import.meta.env.API_URL': '"/api"' } } };`;
  const files = { 'vite.config.ts': config };
  assert.deepEqual(viteRead(context, 'export const url = import.meta.env.APP_URL;', files), []);
  for (const name of ['API_URL', 'OTHER_URL']) {
    assert.deepEqual(viteRead(context, `export const url = import.meta.env.${name};`, files), [
      'vite-env-missing-prefix',
    ]);
  }
});

test('vite-env-missing-prefix ignores unrelated shorthand define keys', (context) => {
  const config = `const APP_VERSION = '"1.0"'; export default { define: { APP_VERSION } };`;
  assert.deepEqual(viteRead(context, 'export const url = import.meta.env.API_URL;', { 'vite.config.ts': config }), [
    'vite-env-missing-prefix',
  ]);
});

test('vite-env-missing-prefix reads the final define on a known exported object', (context) => {
  const config = `export default {
    define: { 'import.meta.env.OLD_VALUE': '"old"' },
    define: { 'import.meta.env.CURRENT_VALUE': '"current"' }
  };`;
  const files = { 'vite.config.js': config };
  assert.deepEqual(viteRead(context, 'export const value = import.meta.env.OLD_VALUE;', files), [
    'vite-env-missing-prefix',
  ]);
  assert.deepEqual(viteRead(context, 'export const value = import.meta.env.CURRENT_VALUE;', files), []);
});

test('vite-env-missing-prefix treats a later opaque config spread as a possible override', (context) => {
  const config = (settings: string) => `const extra = options(); export default { ${settings} };`;
  const read = 'export const url = import.meta.env.OTHER_URL;';
  assert.deepEqual(
    viteRead(context, read, { 'vite.config.ts': config("envPrefix: 'APP_', ...extra, define: {}") }),
    [],
  );
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': config("...extra, envPrefix: 'APP_', define: {}") }), [
    'vite-env-missing-prefix',
  ]);
});

test('expo-env-missing-prefix leaves custom template-key reads quiet', (context) => {
  assert.deepEqual(expoRead(context, 'export const flag = process.env[`EXPO_FEATURE_FLAG`];'), []);
});

test('expo-env-missing-prefix reports custom EXPO_ names and destructured public names', (context) => {
  assert.deepEqual(expoRead(context, 'export const flag = process.env.EXPO_FEATURE_FLAG;'), [
    'expo-env-missing-prefix',
  ]);
  const destructured = 'const { EXPO_PUBLIC_API_URL } = process.env;\nexport { EXPO_PUBLIC_API_URL };';
  assert.deepEqual(expoRead(context, destructured), ['expo-env-missing-prefix']);
  const quiet = [
    "export const url = process.env['EXPO_PUBLIC_API_URL'];",
    'export const url = process.env[`EXPO_PUBLIC_API_URL`];',
    'export const server = process.env.EXPO_SERVER;',
    'export const base = process.env.EXPO_BASE_URL;',
    'export const root = process.env.EXPO_ROUTER_APP_ROOT;',
  ];
  for (const source of quiet) assert.deepEqual(expoRead(context, source), [], source);
});

test('expo-env-missing-prefix reads every Babel config at once and the package.json babel key', (context) => {
  const read = 'export const url = process.env.API_URL;';
  const plugin = JSON.stringify({ plugins: ['transform-inline-environment-variables'] });
  const files = { 'babel.config.js': "module.exports = { presets: ['babel-preset-expo'] };", '.babelrc': plugin };
  assert.deepEqual(expoRead(context, read, files), []);
  assert.deepEqual(expoRead(context, read, { 'babel.config.cts': `export default ${plugin};` }), []);
  const header = "import { Text } from 'react-native';\n" + processDeclaration;
  const manifest = JSON.stringify({ dependencies: { expo: '^53.0.0' }, babel: JSON.parse(plugin) });
  assert.deepEqual(
    ruleIdsIn(context, { 'package.json': manifest, 'app/index.tsx': header + read }, 'app/index.tsx'),
    [],
  );
});

test('vite-env-missing-prefix recognizes direct CommonJS exports and ignores separate helper options', (context) => {
  const cfg = "const pluginOptions = { envPrefix: 'PLUGIN_' }; module.exports = { plugins: [tool(pluginOptions)] };";
  const files = { 'vite.config.cjs': cfg };
  assert.deepEqual(viteRead(context, 'export const value = import.meta.env.PLUGIN_URL;', files), [
    'vite-env-missing-prefix',
  ]);
  assert.deepEqual(viteRead(context, 'export const value = import.meta.env.VITE_URL;', files), []);
});

test('vite-env-missing-prefix leaves unresolved exports and accessor settings indeterminate', (context) => {
  const read = 'export const value = import.meta.env.APP_URL;';
  for (const config of [
    "export default { get envPrefix() { return 'APP_'; } };",
    "const helper = { envPrefix: 'HELPER_' }; export default computeConfig();",
  ]) {
    assert.deepEqual(viteRead(context, read, { 'vite.config.ts': config }), []);
  }
});

test('expo-env-missing-prefix identifies destructured Expo build settings but allows Metro NODE_ENV', (context) => {
  for (const name of ['EXPO_OS', 'EXPO_BASE_URL', 'EXPO_SERVER', 'EXPO_ROUTER_APP_ROOT']) {
    assert.deepEqual(expoRead(context, `export const { ${name} } = process.env;`), ['expo-env-missing-prefix'], name);
    assert.deepEqual(expoRead(context, `export const { ${name} = '' } = process.env;`), [], name);
  }
  assert.deepEqual(expoRead(context, 'export const { NODE_ENV } = process.env;'), []);
});

test('vite-env-missing-prefix ignores a whole-env replacement inside a helper', (context) => {
  const config = `const helper = { define: { 'import.meta.env': {} } }; export default {};`;
  const read = 'export const value = import.meta.env.APP_URL;';
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': config }), ['vite-env-missing-prefix']);
});

test('vite-env-missing-prefix checks known undefined replacements without confusing string values', (context) => {
  const read = 'export const value = import.meta.env.APP_URL;';
  for (const replacement of ['undefined', 'void 0', "'undefined'"]) {
    const config = `export default { define: { 'import.meta.env.APP_URL': ${replacement} } };`;
    assert.deepEqual(viteRead(context, read, { 'vite.config.ts': config }), ['vite-env-missing-prefix']);
  }
  const configuredString = `export default { define: { 'import.meta.env.APP_URL': '"undefined"' } };`;
  const local = `const undefined = '"/api"'; export default { define: { 'import.meta.env.APP_URL': undefined } };`;
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': configuredString }), []);
  assert.deepEqual(viteRead(context, read, { 'vite.config.ts': local }), []);
});

test('vite-env-missing-prefix recognizes package-owned CommonJS config helpers', (context) => {
  const read = 'export const value = import.meta.env.MISSING_URL;';
  const cases = [
    ["const { defineConfig } = require('vite');", 'defineConfig'],
    ["const { defineConfig: config } = require('vite');", 'config'],
    ["const vite = require('vite');", 'vite.defineConfig'],
    ['', "require('vite').defineConfig"],
    ["const config = require('vite').defineConfig;", 'config'],
  ];
  for (const [bindings, helper] of cases) {
    const config = `${bindings} module.exports = ${helper}({ envPrefix: 'APP_' });`;
    assert.deepEqual(viteRead(context, read, { 'vite.config.cjs': config }), ['vite-env-missing-prefix'], helper);
    assert.deepEqual(viteRead(context, read.replace('MISSING_URL', 'APP_URL'), { 'vite.config.cjs': config }), []);
  }
  const unrelated = "const { defineConfig } = require('./helper'); module.exports = defineConfig({});";
  assert.deepEqual(viteRead(context, read, { 'vite.config.cjs': unrelated }), []);
});
