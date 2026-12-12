import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { createAnalyzer } from '../../lib/security/analyze.js';
import { checks } from '../../lib/security/exposure/index.js';
import { ngxEnvPrefixMatch } from '../../lib/security/exposure/ngx-env-prefix.js';
import { tempProject } from '../shared/temp-project.js';

type CleanupContext = Parameters<typeof tempProject>[0];

const analyzeFile = createAnalyzer([{ checks }]);
const ruleId = 'client-env-secret-exposed';
const nuxt = JSON.stringify({ dependencies: { nuxt: '^4.0.0' } });
const angular = JSON.stringify({ dependencies: { '@angular/core': '^20.0.0' } });
const ngxEnv = JSON.stringify({
  dependencies: { '@angular/core': '^20.0.0' },
  devDependencies: { '@ngx-env/builder': '^20.0.0' },
});
const processDeclaration = 'declare const process: { env: Record<string, string | undefined> };\n';

// The rule reads the owning package.json from disk, so each case is a small real project.
function exposedKeys(context: CleanupContext, manifest: string, fileName: string, source: string): string[] {
  const root = tempProject(context, { 'package.json': manifest, [fileName]: source });
  const sourcePath = path.join(root, fileName);
  const program = ts.createProgram([sourcePath], { module: ts.ModuleKind.ESNext, types: [], noEmit: true });
  const sourceFile = program.getSourceFile(sourcePath);
  assert.ok(sourceFile);
  return analyzeFile(program, sourceFile)
    .filter((finding) => finding.ruleId === ruleId)
    .map(({ message }) => /^`([^`]+)`/.exec(message)?.[1] ?? message);
}

test('client-env-secret-exposed: secret keys in Nuxt public runtime config', (context) => {
  const config = (body: string) => `export default defineNuxtConfig({\n  runtimeConfig: ${body},\n});`;
  const scan = (body: string) => exposedKeys(context, nuxt, 'nuxt.config.ts', config(body));
  assert.deepEqual(scan("{ public: { stripeSecretKey: '', apiBase: '/api' } }"), ['stripeSecretKey']);
  assert.deepEqual(scan('{ public: { auth: { clientSecret: process.env.AUTH_SECRET } } }'), ['clientSecret']);
  // Private runtime config stays on the server; publishable keys and sections are not secrets.
  assert.deepEqual(scan("{ stripeSecretKey: '', public: { stripePublishableKey: '' } }"), []);
  assert.deepEqual(scan('{ public: { password: { minLength: 8 } } }'), []);
  const override =
    "export default defineNuxtConfig({ $production: { runtimeConfig: { public: { dbPassword: '' } } } });";
  assert.deepEqual(exposedKeys(context, nuxt, 'nuxt.config.ts', override), ['dbPassword']);
  const withoutNuxt = JSON.stringify({ dependencies: { vue: '^3.5.0' } });
  assert.deepEqual(exposedKeys(context, withoutNuxt, 'nuxt.config.ts', config("{ public: { apiSecret: '' } }")), []);
});

test('client-env-secret-exposed: secret keys in Nuxt app.config', (context) => {
  const scan = (body: string) =>
    exposedKeys(context, nuxt, 'app.config.ts', `export default defineAppConfig(${body});`);
  assert.deepEqual(scan("{ mailer: { apiSecret: 'sk_live' }, title: 'Shop' }"), ['apiSecret']);
  assert.deepEqual(scan("{ apiSecret: '', theme: { primary: 'green' } }"), []);
  // Angular's app.config.ts exports providers, not a Nuxt app config.
  const angularConfig = "export const appConfig = { providers: [], adminPassword: 'x' };";
  assert.deepEqual(exposedKeys(context, angular, 'src/app/app.config.ts', angularConfig), []);
});

test('client-env-secret-exposed: secret keys in Angular environment files', (context) => {
  const scan = (fileName: string, body: string) =>
    exposedKeys(context, angular, fileName, `export const environment = ${body};`);
  const body = "{ production: true, firebase: { apiKey: 'AIza' }, stripeSecretKey: 'sk_live_x' }";
  assert.deepEqual(scan('src/environments/environment.ts', body), ['stripeSecretKey']);
  assert.deepEqual(scan('src/environments/environment.prod.ts', "{ auth0: { clientSecret: 'x' } } as const"), [
    'clientSecret',
  ]);
  assert.deepEqual(scan('src/environments/environment.ts', "{ apiSecret: '', production: false }"), []);
  assert.deepEqual(scan('src/app/environment.ts', "{ apiSecret: 'x' }"), []);
  const local = "const environment = { apiSecret: 'x' };\nexport default {};";
  assert.deepEqual(exposedKeys(context, angular, 'src/environments/environment.ts', local), []);
});

test('client-env-secret-exposed: @ngx-env/builder NG_APP_ variables', (context) => {
  const read = `${processDeclaration}export const secret = process.env.NG_APP_STRIPE_SECRET_KEY;\nexport const key = import.meta.env.NG_APP_DB_PASSWORD;`;
  assert.deepEqual(exposedKeys(context, ngxEnv, 'src/main.ts', read), [
    'NG_APP_STRIPE_SECRET_KEY',
    'NG_APP_DB_PASSWORD',
  ]);
  assert.deepEqual(exposedKeys(context, angular, 'src/main.ts', read), []);
  const publicName = `${processDeclaration}export const key = process.env.NG_APP_STRIPE_PUBLISHABLE_KEY;`;
  assert.deepEqual(exposedKeys(context, ngxEnv, 'src/main.ts', publicName), []);
});

test('client-env-secret-exposed: a custom ngxEnv prefix that excludes NG_APP_ keeps those reads quiet', (context) => {
  const read = `${processDeclaration}export const secret = process.env.NG_APP_STRIPE_SECRET_KEY;`;
  const workspace = (prefix: string) =>
    JSON.stringify({ projects: { shop: { architect: { build: { options: { ngxEnv: { prefix } } } } } } });
  const scan = (prefix: string) => {
    const root = tempProject(context, {
      'package.json': ngxEnv,
      'angular.json': workspace(prefix),
      'src/main.ts': read,
    });
    const sourcePath = path.join(root, 'src/main.ts');
    const program = ts.createProgram([sourcePath], { module: ts.ModuleKind.ESNext, types: [], noEmit: true });
    const sourceFile = program.getSourceFile(sourcePath);
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId).length;
  };
  assert.equal(scan('NGX_'), 0);
  assert.equal(scan('(NG|ORG)_'), 1);
  assert.equal(scan('(unclosed'), 0);
});

test('client-env-secret-exposed: shorthand keys, export lists and acronym keys', (context) => {
  const environment = 'src/environments/environment.ts';
  const shorthand = "const stripeSecretKey = 'sk_live_x';\nexport const environment = { stripeSecretKey };";
  assert.deepEqual(exposedKeys(context, angular, environment, shorthand), ['stripeSecretKey']);
  const emptyShorthand = "const stripeSecretKey = '';\nexport const environment = { stripeSecretKey };";
  assert.deepEqual(exposedKeys(context, angular, environment, emptyShorthand), []);
  const listed = "const environment = { apiSecret: 'x' };\nexport { environment };";
  assert.deepEqual(exposedKeys(context, angular, environment, listed), ['apiSecret']);
  const typeOnly = "const environment = { apiSecret: 'x' };\nexport type { environment };";
  assert.deepEqual(exposedKeys(context, angular, environment, typeOnly), []);
  const acronym =
    "export const environment = { auth: { clientIDSecret: 'x', clientID: 'y', APISecret: 'x', JWTSecret: 'y' } };";
  assert.deepEqual(exposedKeys(context, angular, environment, acronym), ['clientIDSecret', 'APISecret', 'JWTSecret']);
  const nuxtShorthand =
    'const apiSecret = process.env.API_SECRET;\nexport default defineNuxtConfig({ runtimeConfig: { public: { apiSecret } } });';
  assert.deepEqual(exposedKeys(context, nuxt, 'nuxt.config.ts', nuxtShorthand), ['apiSecret']);
});

test('client-env-secret-exposed: leaves proven shorthand placeholders quiet', (context) => {
  const environment = 'src/environments/environment.ts';
  const config = 'export const environment = { stripeSecretKey };';
  assert.deepEqual(exposedKeys(context, angular, environment, `const stripeSecretKey = void 0; ${config}`), []);
  assert.deepEqual(exposedKeys(context, angular, environment, `const { stripeSecretKey = '' } = {}; ${config}`), []);
  assert.deepEqual(
    exposedKeys(context, angular, environment, `const { stripeSecretKey = '' } = { locale: 'en' }; ${config}`),
    [],
  );
  assert.deepEqual(
    exposedKeys(
      context,
      angular,
      environment,
      `const { stripeSecretKey = '' } = { __proto__: { stripeSecretKey: 'configured' } }; ${config}`,
    ),
    ['stripeSecretKey'],
  );
  assert.deepEqual(
    exposedKeys(context, angular, environment, `const { stripeSecretKey } = { stripeSecretKey: '' }; ${config}`),
    [],
  );
  assert.deepEqual(
    exposedKeys(
      context,
      angular,
      environment,
      `const { stripeSecretKey = 'configured' } = { stripeSecretKey: void 0 }; ${config}`,
    ),
    ['stripeSecretKey'],
  );
  const unknown = `declare const settings: { stripeSecretKey?: string };
    const { stripeSecretKey = '' } = settings; ${config}`;
  assert.deepEqual(exposedKeys(context, angular, environment, unknown), ['stripeSecretKey']);
});

test('client-env-secret-exposed: a mutable shorthand captures earlier writes to the same binding', (context) => {
  const file = 'src/environments/environment.ts';
  const declaration = "let stripeSecretKey = '';";
  const config = 'export const environment = { stripeSecretKey };';
  const set = "stripeSecretKey = 'configured';";
  assert.deepEqual(exposedKeys(context, angular, file, `${declaration} ${set} ${config}`), ['stripeSecretKey']);
  assert.deepEqual(
    exposedKeys(context, angular, file, `${declaration} refresh(); ${config} function refresh() { ${set} }`),
    ['stripeSecretKey'],
  );
  assert.deepEqual(exposedKeys(context, angular, file, `${declaration} ${config} ${set}`), []);
  assert.deepEqual(exposedKeys(context, angular, file, `${declaration} stripeSecretKey = ' '; ${config}`), []);
  const writer = `function refresh() { ${set} }`;
  assert.deepEqual(exposedKeys(context, angular, file, `${declaration} ${writer} ${config}`), []);
  assert.deepEqual(exposedKeys(context, angular, file, `${declaration} ${writer} ${config} refresh();`), []);
  const shadowed = `${declaration} function refresh() { ${declaration} ${set} } refresh(); ${config}`;
  assert.deepEqual(exposedKeys(context, angular, file, shadowed), []);
});

test('client-env-secret-exposed: distinguishes known undefined captures from unknown bindings', (context) => {
  const file = 'src/environments/environment.ts';
  const config = 'export const environment = { stripeSecretKey };';
  assert.deepEqual(exposedKeys(context, angular, file, `let stripeSecretKey: string | undefined; ${config}`), []);
  assert.deepEqual(
    exposedKeys(context, angular, file, `const { stripeSecretKey } = { appName: 'Example' }; ${config}`),
    [],
  );
  assert.deepEqual(
    exposedKeys(context, angular, file, `let stripeSecretKey: string; stripeSecretKey = 'configured'; ${config}`),
    ['stripeSecretKey'],
  );
  assert.deepEqual(exposedKeys(context, angular, file, `declare const stripeSecretKey: string; ${config}`), [
    'stripeSecretKey',
  ]);
});

test('client-env-secret-exposed: a shorthand includes an earlier same-binding var initializer', (context) => {
  const file = 'src/environments/environment.ts';
  const start = "var stripeSecretKey = '';";
  const later = "var stripeSecretKey = 'configured';";
  const config = 'export const environment = { stripeSecretKey };';
  assert.deepEqual(exposedKeys(context, angular, file, `${start} ${later} ${config}`), ['stripeSecretKey']);
  assert.deepEqual(exposedKeys(context, angular, file, `${start} ${config} ${later}`), []);
});

test('client-env-secret-exposed: a local undefined binding is resolved before treating it as valueless', (context) => {
  const environment = 'src/environments/environment.ts';
  const config = 'export const environment = { stripeSecretKey: undefined };';
  assert.deepEqual(exposedKeys(context, angular, environment, config), []);
  assert.deepEqual(exposedKeys(context, angular, environment, `const undefined = 'configured'; ${config}`), [
    'stripeSecretKey',
  ]);
});

test('client-env-secret-exposed: signed numbers hold no secret', (context) => {
  const source = 'export const environment = { sessionSecret: -1, adminPassword: +0 };';
  assert.deepEqual(exposedKeys(context, angular, 'src/environments/environment.ts', source), []);
});

test('client-env-secret-exposed: ngxEnv prefix of the project that owns the file', (context) => {
  const read = `${processDeclaration}export const secret = process.env.NG_APP_STRIPE_SECRET_KEY;`;
  const project = (root: string, prefix?: string) => ({
    root,
    architect: { build: { options: { ngxEnv: { prefix } } } },
  });
  const scan = (prefixes: { shop?: string; admin?: string }, fileName: string) => {
    const workspace = JSON.stringify({
      projects: { shop: project('', prefixes.shop), admin: project('projects/admin', prefixes.admin) },
    });
    const root = tempProject(context, { 'package.json': ngxEnv, 'angular.json': workspace, [fileName]: read });
    const sourcePath = path.join(root, fileName);
    const program = ts.createProgram([sourcePath], { module: ts.ModuleKind.ESNext, types: [], noEmit: true });
    const sourceFile = program.getSourceFile(sourcePath);
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId).length;
  };
  assert.equal(scan({ admin: 'ADMIN_' }, 'src/main.ts'), 1);
  assert.equal(scan({ shop: 'NG_APP_', admin: 'ADMIN_' }, 'src/main.ts'), 1);
  assert.equal(scan({ shop: 'NG_APP_', admin: 'ADMIN_' }, 'projects/admin/src/main.ts'), 0);
  assert.equal(scan({ shop: 'SHOP_', admin: 'NG_APP_' }, 'projects/admin/src/main.ts'), 1);
  assert.equal(scan({ shop: `NG_APP_|${'X'.repeat(120)}`, admin: 'ADMIN_' }, 'src/main.ts'), 1);
});

test('client-env-secret-exposed: reports an Angular env read embedded by one build configuration', (context) => {
  const file = 'projects/shop/src/main.ts';
  const source = `${processDeclaration}export const config = process.env.NG_APP_SESSION_SECRET;`;
  const workspace = JSON.stringify({
    projects: {
      shop: {
        root: 'projects/shop',
        architect: {
          build: {
            options: { ngxEnv: { prefix: 'SHOP_' } },
            configurations: {
              development: { ngxEnv: { prefix: 'DEV_' } },
              production: { ngxEnv: { prefix: 'NG_APP_' } },
            },
          },
        },
      },
    },
  });
  const root = tempProject(context, { 'package.json': ngxEnv, 'angular.json': workspace, [file]: source });
  const sourcePath = path.join(root, file);
  const program = ts.createProgram([sourcePath], { module: ts.ModuleKind.ESNext, types: [], noEmit: true });
  const sourceFile = program.getSourceFile(sourcePath);
  assert.ok(sourceFile);
  assert.equal(analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId).length, 1);
});

test('client-env-secret-exposed: distinguishes an unconditional clear from a possible one', (context) => {
  const file = 'src/environments/environment.ts';
  const initial = "let stripeSecretKey = 'configured';";
  const capture = 'export const environment = { stripeSecretKey };';
  const clear = "stripeSecretKey = '';";
  assert.deepEqual(exposedKeys(context, angular, file, `${initial} ${clear} ${capture}`), []);
  assert.deepEqual(exposedKeys(context, angular, file, `${initial} if (maybe) ${clear} ${capture}`), [
    'stripeSecretKey',
  ]);
  const restore = "function restore() { stripeSecretKey = 'configured'; }";
  assert.deepEqual(exposedKeys(context, angular, file, `${initial} ${restore} ${clear} restore(); ${capture}`), [
    'stripeSecretKey',
  ]);
});

test('client-env-secret-exposed: ignores non-build targets when determining Angular publication', (context) => {
  const file = 'src/main.ts';
  const source = `${processDeclaration}export const config = process.env.NG_APP_SESSION_SECRET;`;
  const workspace = JSON.stringify({
    projects: {
      shop: {
        root: '',
        targets: {
          build: { options: { ngxEnv: { prefix: 'SHOP_' } } },
          test: { options: { ngxEnv: { prefix: 'NG_APP_' } } },
          serve: { options: { ngxEnv: { prefix: 'NG_APP_' } } },
        },
      },
    },
  });
  const root = tempProject(context, { 'package.json': ngxEnv, 'angular.json': workspace, [file]: source });
  const sourcePath = path.join(root, file);
  const program = ts.createProgram([sourcePath], { module: ts.ModuleKind.ESNext, types: [], noEmit: true });
  const sourceFile = program.getSourceFile(sourcePath);
  assert.ok(sourceFile);
  assert.equal(analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId).length, 0);
});

test('Angular prefix matching distinguishes unsupported patterns from literal misses', (context) => {
  const root = tempProject(context, {
    'angular.json': JSON.stringify({
      projects: {
        shop: {
          root: '',
          architect: { build: { options: { ngxEnv: { prefix: 'NG_APP_[A-Z]+' } } } },
        },
      },
    }),
  });
  assert.equal(ngxEnvPrefixMatch(path.join(root, 'src/main.ts'), 'NG_APP_SESSION_SECRET'), 'unknown');
});
