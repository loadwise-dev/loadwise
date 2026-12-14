import fs from 'node:fs';
import path from 'node:path';
import { test } from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../shared/temp-project.js';
import assert from 'node:assert/strict';
import ts from 'typescript';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import { checks } from '../../lib/security/exposure/index.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const analyzeFile = createAnalyzer([{ checks }]);
const compilerOptions = { lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'], jsx: ts.JsxEmit.Preserve };

const stubs = {
  react: {
    'node_modules/@types/react/index.d.ts':
      'declare global { namespace JSX { interface IntrinsicElements { [name: string]: any } } }\nexport {};',
  },
  nextNavigation: {
    'node_modules/next/navigation.d.ts':
      'export declare function useSearchParams(): { get(name: string): string | null };\nexport declare function useRouter(): { push(url: string): void };',
  },
  nextRouter: {
    'node_modules/next/router.d.ts':
      'export declare function useRouter(): { query: Record<string, string | string[] | undefined> };',
  },
  nextLink: {
    'node_modules/next/link.d.ts':
      'declare function Link(props: { href: string; children?: unknown }): unknown;\nexport default Link;',
  },
  reactRouter: {
    'node_modules/react-router-dom/index.d.ts':
      'export declare function useSearchParams(): [{ get(name: string): string | null }, (value: string) => void];',
  },
};

function findingsOf(ruleId: string, source: string, files: Record<string, string> = {}, fileName = 'main.ts') {
  return withProgram(
    fileName === 'main.ts' ? source : '',
    { ...(fileName === 'main.ts' ? {} : { [fileName]: source }), ...files },
    (program: ProgramAdapter) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program
        .getSourceFiles()
        .find((file) => file.fileName.replaceAll('\\', '/').endsWith(`/${fileName}`));
      assert.ok(sourceFile);
      return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId);
    },
    compilerOptions,
  );
}

const processDeclaration = 'declare const process: { env: Record<string, string | undefined> };\n';

test('client-env-secret-exposed: secret-named variables under a browser prefix are reported', () => {
  const sources = [
    'const key = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;',
    "const key = process.env['NEXT_PUBLIC_SUPABASE_SERVICE_ROLE_KEY'];",
    'const token = process.env.NEXT_PUBLIC_AWS_SECRET_ACCESS_TOKEN;',
    'const password = process.env.REACT_APP_ADMIN_PASSWORD;',
    'const secret = process.env.EXPO_PUBLIC_CLIENT_SECRET;',
    // babel-preset-expo inlines a plain string key as well as the dot form.
    "const secret = process.env['EXPO_PUBLIC_CLIENT_SECRET'];",
    'const key = import.meta.env.VITE_AWS_SECRET_ACCESS_KEY;',
    'const key = import.meta.env.VITE_JWT_PRIVATE_KEY;',
  ];
  for (const source of sources) {
    const found = findingsOf('client-env-secret-exposed', processDeclaration + source);
    assert.equal(found.length, 1, source);
    assert.equal(found[0].contextualReason, undefined, source);
  }
});

test('client-env-secret-exposed: the message names the variable and prefix only', () => {
  const [finding] = findingsOf(
    'client-env-secret-exposed',
    processDeclaration + 'const key = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;',
  );
  assert.match(
    finding.message,
    /^`NEXT_PUBLIC_STRIPE_SECRET_KEY` is a secret-named variable with the browser-exposed `NEXT_PUBLIC_` prefix/,
  );
});

test('client-env-secret-exposed: SvelteKit public env imports', () => {
  const staticImport =
    "import { PUBLIC_STRIPE_SECRET_KEY } from '$env/static/public';\nexport const key = PUBLIC_STRIPE_SECRET_KEY;";
  const dynamicImport = "import { env } from '$env/dynamic/public';\nexport const key = env.PUBLIC_DB_PASSWORD;";
  assert.equal(findingsOf('client-env-secret-exposed', staticImport).length, 1);
  assert.equal(findingsOf('client-env-secret-exposed', dynamicImport).length, 1);
  const typeOnlyImports = [
    "import type { PUBLIC_DB_PASSWORD } from '$env/static/public';\nexport type Password = typeof PUBLIC_DB_PASSWORD;",
    "import { type PUBLIC_DB_PASSWORD } from '$env/static/public';\nexport type Password = typeof PUBLIC_DB_PASSWORD;",
  ];
  for (const source of typeOnlyImports) assert.equal(findingsOf('client-env-secret-exposed', source).length, 0, source);
  const privateImport =
    "import { STRIPE_SECRET_KEY } from '$env/static/private';\nexport const key = STRIPE_SECRET_KEY;";
  assert.equal(findingsOf('client-env-secret-exposed', privateImport).length, 0);
});

test('client-env-secret-exposed: publishable, anon and public keys, flags and server-only names are clean', () => {
  const sources = [
    'process.env.NEXT_PUBLIC_STRIPE_PUBLISHABLE_KEY;',
    'process.env.NEXT_PUBLIC_SUPABASE_ANON_KEY;',
    'process.env.NEXT_PUBLIC_VAPID_PUBLIC_KEY;',
    'process.env.NEXT_PUBLIC_RECAPTCHA_SITE_KEY;',
    'process.env.NEXT_PUBLIC_SENTRY_DSN;',
    'process.env.NEXT_PUBLIC_OAUTH_CLIENT_ID;',
    'process.env.NEXT_PUBLIC_MIXPANEL_TOKEN;',
    'process.env.NEXT_PUBLIC_MAPBOX_ACCESS_TOKEN;',
    'process.env.NEXT_PUBLIC_DISABLE_PASSWORD_LOGIN;',
    'process.env.NEXT_PUBLIC_SECRET_SANTA_URL;',
    'process.env.STRIPE_SECRET_KEY;',
    'process.env.SUPABASE_SERVICE_ROLE_KEY;',
    'process.env.VITE_STRIPE_SECRET_KEY;',
    'import.meta.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;',
    'import.meta.env.VITE_CLERK_PUBLISHABLE_KEY;',
    // Nuxt exposes only declared public runtime config; Expo does not inline a template key.
    'process.env.NUXT_PUBLIC_DATABASE_URL;',
    'process.env[`EXPO_PUBLIC_CLIENT_SECRET`];',
    // Plain Vite exposes only `VITE_` on import.meta.env; `PUBLIC_` is Astro's prefix.
    'import.meta.env.PUBLIC_DB_PASSWORD;',
    'const config = { env: { NEXT_PUBLIC_STRIPE_SECRET_KEY: 1 } };\nconfig.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;',
  ];
  for (const source of sources)
    assert.equal(findingsOf('client-env-secret-exposed', processDeclaration + source).length, 0, source);
});

test('client-env-secret-exposed: a local process binding is not the environment the build inlines', () => {
  const shadowed = [
    "const process = { env: { NEXT_PUBLIC_STRIPE_SECRET_KEY: 'x' } };\nexport const key = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;",
    'export function read(process: { env: Record<string, string> }) {\n  return process.env.REACT_APP_ADMIN_PASSWORD;\n}',
  ];
  for (const source of shadowed) assert.equal(findingsOf('client-env-secret-exposed', source).length, 0, source);
  const global = [
    'export const key = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;',
    'declare global {\n  var process: { env: Record<string, string | undefined> };\n}\nexport const key = process.env.NEXT_PUBLIC_STRIPE_SECRET_KEY;',
    `${processDeclaration}function local() {\n  const process = { env: {} };\n  return process;\n}\nexport const key = (process).env.NEXT_PUBLIC_STRIPE_SECRET_KEY;`,
  ];
  for (const source of global) assert.equal(findingsOf('client-env-secret-exposed', source).length, 1, source);
});

test('client-env-secret-exposed: only a constant key names a variable', () => {
  const constant = [
    'const key = process.env[`NEXT_PUBLIC_STRIPE_SECRET_KEY`];',
    "const key = process.env[('NEXT_PUBLIC_STRIPE_SECRET_KEY')];",
    "const key = import.meta.env['VITE_AWS_SECRET_ACCESS_KEY'];",
  ];
  for (const source of constant)
    assert.equal(findingsOf('client-env-secret-exposed', processDeclaration + source).length, 1, source);
  const dynamic = "declare const name: 'NEXT_PUBLIC_STRIPE_SECRET_KEY';\nconst key = process.env[name];";
  assert.equal(findingsOf('client-env-secret-exposed', processDeclaration + dynamic).length, 0);
});

const reactHeader = "import * as React from 'react';\n";
const react18 = { dependencies: { react: '^18.2.0', 'react-dom': '^18.2.0' } };
const urlStubs = {
  ...stubs.react,
  ...stubs.nextNavigation,
  ...stubs.nextRouter,
  ...stubs.nextLink,
  ...stubs.reactRouter,
};

type ProjectScan = (ruleId: string, source: string, fileName?: string) => ReturnType<typeof analyzeFile>;

// Both rules read the project's package.json from disk, so these fixtures are real files. The outer
// manifest pins an unreadable React version, so no package.json above the temporary directory can
// change the answer.
function withDiskProject<Result>(
  manifest: object | null,
  callback: (scan: ProjectScan, writeManifest: (next: object) => void) => Result,
  outerManifest: object = { dependencies: { react: 'latest' } },
) {
  const outer = createTempDirectory('loadwise-frontend-');
  const directory = path.join(outer, 'app');
  const writeFile = (name: string, content: string) => {
    const file = path.join(directory, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, content);
  };
  const writeManifest = (next: object) => writeFile('package.json', JSON.stringify(next));
  try {
    fs.writeFileSync(path.join(outer, 'package.json'), JSON.stringify(outerManifest));
    for (const [name, content] of Object.entries(urlStubs)) writeFile(name, content);
    if (manifest) writeManifest(manifest);
    const scan: ProjectScan = (ruleId, source, fileName = 'view.tsx') => {
      writeFile(fileName, source);
      const sourcePath = path.join(directory, fileName);
      const program = ts.createProgram([sourcePath], {
        ...compilerOptions,
        module: ts.ModuleKind.ESNext,
        moduleResolution: ts.ModuleResolutionKind.Bundler,
        types: [],
        noEmit: true,
      });
      const sourceFile = program.getSourceFile(sourcePath);
      assert.ok(sourceFile);
      return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId);
    };
    return callback(scan, writeManifest);
  } finally {
    removeTempDirectory(outer);
  }
}

function urlFindingsOf(source: string, manifest: object | null = react18) {
  return withDiskProject(manifest, (scan) => scan('jsx-javascript-url', source));
}

test('client-env-secret-exposed: import.meta.env.PUBLIC_ is exposed in Astro projects, VITE_ is not', () => {
  const astro = { dependencies: { astro: '^5.0.0' } };
  const scan = (source: string) =>
    withDiskProject(astro, (scanProject) => scanProject('client-env-secret-exposed', source, 'env.ts'));
  assert.equal(scan('export const key = import.meta.env.PUBLIC_API_SECRET;').length, 1);
  assert.equal(scan('export const key = import.meta.env.VITE_API_SECRET;').length, 0);
});

test('client-env-secret-exposed: a Vite app nested under an Astro workspace root keeps the Vite prefix', () => {
  const viteApp = { devDependencies: { vite: '^6.0.0' } };
  const astroRoot = { dependencies: { astro: '^5.0.0', react: 'latest' } };
  const scan = (source: string) =>
    withDiskProject(viteApp, (scanProject) => scanProject('client-env-secret-exposed', source, 'env.ts'), astroRoot);
  assert.equal(scan('export const key = import.meta.env.VITE_API_SECRET;').length, 1);
  assert.equal(scan('export const key = import.meta.env.PUBLIC_API_SECRET;').length, 0);
});

test('client-env-secret-exposed: process.env prefixes stay quiet in a Vite package without their framework', () => {
  const read = `${processDeclaration}export const key = process.env.NEXT_PUBLIC_DB_PASSWORD;`;
  const scan = (manifest: object) =>
    withDiskProject(manifest, (scanProject) => scanProject('client-env-secret-exposed', read, 'env.ts'));
  assert.equal(scan({ devDependencies: { vite: '^6.0.0' } }).length, 0);
  assert.equal(scan({ dependencies: { next: '^15.0.0' }, devDependencies: { vite: '^6.0.0' } }).length, 1);
  assert.equal(scan({ dependencies: { next: '^15.0.0' } }).length, 1);
});

test('jsx-javascript-url: untrusted values that start a link, form action or frame src are reported', () => {
  const sources = [
    `${reactHeader}export const View = () => <a href={location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}const target = new URLSearchParams(location.search).get('next');\nexport const View = () => <a href={target ?? '/'}>Go</a>;`,
    `${reactHeader}export const View = () => <form action={decodeURIComponent(window.location.hash.substring(1))} />;`,
    `${reactHeader}export const View = () => <iframe src={location.hash.slice(1)} />;`,
    `${reactHeader}import { useSearchParams } from 'next/navigation';\nexport function View() { const params = useSearchParams(); return <a href={params.get('callbackUrl') || '/'}>Back</a>; }`,
    `${reactHeader}import { useSearchParams } from 'react-router-dom';\nexport function View() { const [params] = useSearchParams(); const next = params.get('next'); return <button formAction={next ?? ''} />; }`,
    `${reactHeader}import { useRouter } from 'next/router';\nexport function View() { const router = useRouter(); return <a href={String(router.query.redirect)}>Back</a>; }`,
    `${reactHeader}import Link from 'next/link';\nimport { useSearchParams } from 'next/navigation';\nexport function View() { const params = useSearchParams(); return <Link href={params.get('next') ?? '/'}>Back</Link>; }`,
    `${reactHeader}export const View = () => <a href={'' + location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={\`  \${location.hash.slice(1)}\`}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={location.pathname.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={new URL(location.href).searchParams.get('next') ?? '/'}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={new URL(location.href).hash.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={String(location.hash.slice(1))}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={('/' + location.hash.slice(1)).slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={\`/\${location.hash.slice(1)}\`.substring(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={decodeURIComponent(encodeURIComponent(location.hash.slice(1)))}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={location.hash && location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={\`/\${'x'}\${location.hash.slice(1)}\`.slice(2)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={(' ' + '\\t') + location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={window.String(location.hash.slice(1))}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={'java' + location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={\`javascript:openItem(\${location.hash.slice(1)})\`}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={\` JaVa\\tScript\${location.hash.slice(1)}\`}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={location.hash.slice(1).toLowerCase()}>Go</a>;`,
    `${reactHeader}const target = location.hash.slice(1);\nconst other = location.hash.slice(1);\nexport const View = () => <a href={new URL(other, location.origin).protocol === 'https:' ? target : '/'}>Go</a>;`,
  ];
  for (const source of sources) {
    const found = urlFindingsOf(source);
    assert.equal(found.length, 1, source);
    assert.equal(found[0].contextualReason, undefined, source);
  }
});

test('jsx-javascript-url: constant prefixes, own addresses, props, fetched data and checked URLs are clean', () => {
  const sources = [
    `${reactHeader}export const View = () => <a href={\`/search?q=\${location.search}\`}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={'/login?next=' + encodeURIComponent(location.hash)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={location.href}>Share</a>;`,
    `${reactHeader}export const View = () => <a href={location.hash}>Anchor</a>;`,
    `${reactHeader}export const View = () => <a href={location.search || '?'}>Reload</a>;`,
    `${reactHeader}export const View = () => <a href={document.referrer || '/'}>Back</a>;`,
    `${reactHeader}export const View = ({ url }: { url: string }) => <a href={url}>Go</a>;`,
    `${reactHeader}declare const data: { url: string };\nexport const View = () => <a href={data.url}>Go</a>;`,
    `${reactHeader}declare function safeUrl(value: string | null): string;\nconst target = new URLSearchParams(location.search).get('next');\nexport const View = () => <a href={safeUrl(target)}>Go</a>;`,
    `${reactHeader}export const View = () => <img src={location.hash.slice(1)} />;`,
    `${reactHeader}export const View = () => <a title={location.hash}>Go</a>;`,
    `${reactHeader}declare function Custom(props: { href: string }): null;\nexport const View = () => <Custom href={location.hash} />;`,
    `${reactHeader}import { useRouter } from 'next/navigation';\nexport function View() { const router = useRouter(); return <a href={'/' + String(router)}>Go</a>; }`,
    `${reactHeader}export const View = () => <a href={decodeURIComponent(location.hash)}>Anchor</a>;`,
    `${reactHeader}export const View = () => <a href={String(location.hash)}>Anchor</a>;`,
    `${reactHeader}export const View = () => <a href={('/' + location.hash.slice(1)).slice(0, 80)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={('/?q=' + location.search).toLowerCase()}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={decodeURI(encodeURIComponent(location.hash.slice(1)))}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={decodeURIComponent(encodeURI(encodeURIComponent(location.hash.slice(1))))}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={location.hash && '/safe'}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={('/' + '/') + location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}const target = location.hash.slice(1);\nexport const View = () => <a href={new URL(target, location.origin).protocol === 'https:' ? target : '/'}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={new URL(location.hash.slice(1), location.origin).origin}>Home</a>;`,
    `${reactHeader}export const View = () => <a href={location.hash.slice(0, 80)}>Anchor</a>;`,
    `${reactHeader}export const View = () => <a href={location.hash.toLowerCase()}>Anchor</a>;`,
    `${reactHeader}export const View = () => <a href={'https://' + location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={'javax' + location.hash.slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={encodeURIComponent(location.hash.slice(1))}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={' ' + location.href}>Share</a>;`,
    `${reactHeader}export const View = () => <a href={new URL(location.href).origin}>Home</a>;`,
    `${reactHeader}export const View = () => <a href={location.origin.slice(0)}>Home</a>;`,
    `${reactHeader}export const View = () => <div href={location.hash.slice(1)} />;`,
    `${reactHeader}export const View = () => <span action={location.hash.slice(1)} />;`,
  ];
  for (const source of sources) assert.equal(urlFindingsOf(source).length, 0, source);
});

test('jsx-javascript-url: bracket reads of URL sources, readers and methods are read like dot reads', () => {
  const untrusted = [
    `${reactHeader}export const View = () => <a href={location['hash'].slice(1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={window['location'].hash['slice'](1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={window['location'].hash[('slice')](1)}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={document['referrer'].substring(1)}>Back</a>;`,
    `${reactHeader}import { useSearchParams } from 'next/navigation';\nexport function View() { const params = useSearchParams(); return <a href={params['get']('next') ?? '/'}>Back</a>; }`,
    `${reactHeader}import { useRouter } from 'next/router';\nexport function View() { const router = useRouter(); return <a href={String(router['query'].redirect)}>Back</a>; }`,
  ];
  for (const source of untrusted) assert.equal(urlFindingsOf(source).length, 1, source);
  const clean = [
    `${reactHeader}export const View = () => <a href={location['hash']}>Anchor</a>;`,
    `${reactHeader}export const View = () => <a href={window['location']['href']}>Share</a>;`,
    `${reactHeader}export const View = () => <a href={location['hash']['slice'](0, 80)}>Anchor</a>;`,
    `${reactHeader}export const View = () => <a href={location['hash'][('slice')](0, 80)}>Anchor</a>;`,
    `${reactHeader}const local = { slice: (value: string) => value };\nexport const View = () => <a href={local[('slice')](location.hash.slice(1))}>Local</a>;`,
    `${reactHeader}export const View = () => <a href={encodeURIComponent(location['hash'].slice(1))}>Go</a>;`,
    `${reactHeader}export const View = () => <a href={new URL(location['hash'].slice(1), location.origin)['origin']}>Home</a>;`,
    `${reactHeader}const target = location.hash.slice(1);\nexport const View = () => <a href={new URL(target, location.origin)['protocol'] === 'https:' ? target : '/'}>Go</a>;`,
    `${reactHeader}const location = { hash: '#top' };\nexport const View = () => <a href={location['hash'].slice(1)}>Go</a>;`,
    `${reactHeader}declare const params: Map<string, string>;\nexport const View = () => <a href={params['get']('next') ?? '/'}>Go</a>;`,
  ];
  for (const source of clean) assert.equal(urlFindingsOf(source).length, 0, source);
});

test('jsx-javascript-url: standard string toString retains the relative URL prefix', () => {
  const render = (expression: string) => reactHeader + `export const View = () => <a href={${expression}}>Preview</a>;`;
  for (const expression of ['location.hash.toString()', "location.hash[('toString')]()"])
    assert.equal(urlFindingsOf(render(expression)).length, 0, expression);
  assert.equal(urlFindingsOf(render('location.hash.slice(1).toString()')).length, 1);
  assert.equal(urlFindingsOf(render('(location.hash as unknown as Object).toString()')).length, 0);
  assert.equal(urlFindingsOf(render("(location.hash as unknown as Object)['toString']()")).length, 0);
  assert.equal(urlFindingsOf(render('(location.hash.slice(1) as unknown as Object).toString()')).length, 1);
  assert.equal(urlFindingsOf(render('(location.hash as unknown as String).toString()')).length, 0);
  const custom = `${reactHeader}const custom = { toString: () => location.hash.slice(1) };\nexport const View = () => <a href={custom['toString']()}>Preview</a>;`;
  assert.equal(urlFindingsOf(custom).length, 0);
});

test('jsx-javascript-url: slice without a start retains the relative URL prefix', () => {
  const render = (expression: string) => reactHeader + `export const View = () => <a href={${expression}}>Preview</a>;`;
  for (const expression of ['location.hash.slice()', "location.hash['slice']()"])
    assert.equal(urlFindingsOf(render(expression)).length, 0, expression);
  assert.equal(urlFindingsOf(render('location.hash.slice(1).slice()')).length, 1);
  assert.equal(urlFindingsOf(render("location.hash['slice'](1)")).length, 1);
});

test('jsx-javascript-url: negative substring starts retain the relative URL prefix', () => {
  const render = (expression: string) => reactHeader + `export const View = () => <a href={${expression}}>Preview</a>;`;
  for (const expression of ['location.hash.substring(-2)', "location.hash['substring']((-2), 4)"])
    assert.equal(urlFindingsOf(render(expression)).length, 0, expression);
  for (const expression of ['location.hash.substring(1)', 'location.hash.slice(-2)', 'location.hash.substr(-2)'])
    assert.equal(urlFindingsOf(render(expression)).length, 1, expression);
});

test('jsx-javascript-url: only the branch proving the input protocol is guarded', () => {
  const declarations = reactHeader + 'const target = location.hash.slice(1);\n';
  for (const member of ['.protocol', "['protocol']"]) {
    const protocol = 'new URL(target, location.origin)' + member;
    const cases = [
      { condition: protocol + " === 'https:'", truthy: 0, falsy: 1 },
      { condition: "'http:' !== " + protocol, truthy: 1, falsy: 0 },
      { condition: protocol + " === 'mailto:'", truthy: 1, falsy: 1 },
      { condition: protocol, truthy: 1, falsy: 1 },
      { condition: protocol + " === 'http:' || location.search", truthy: 1, falsy: 1 },
    ];
    for (const { condition, truthy, falsy } of cases) {
      const render = (left: string, right: string) =>
        declarations + `export const View = () => <a href={${condition} ? ${left} : ${right}}>Go</a>;`;
      const lines = (source: string) => urlFindingsOf(source).map(({ line }) => line);
      assert.deepEqual(lines(render('target', "'/'")), truthy ? [3] : [], condition);
      assert.deepEqual(lines(render("'/'", 'target')), falsy ? [3] : [], condition);
    }
  }
});

test('jsx-javascript-url: form field values and postMessage payloads stay untrusted sources', () => {
  const sources = [
    `${reactHeader}declare const input: HTMLInputElement;\nexport const View = () => <a href={input.value}>Go</a>;`,
    `${reactHeader}declare const event: MessageEvent<string>;\nexport const View = () => <a href={event.data}>Go</a>;`,
  ];
  for (const source of sources) assert.equal(urlFindingsOf(source).length, 1, source);
});

test('jsx-javascript-url: only React 18 and older or Preact render javascript: URLs as written', () => {
  const source = `${reactHeader}export const View = () => <a href={location.hash.slice(1)}>Go</a>;`;
  // null: no package.json at all.
  const projects: [object | null, number][] = [
    [{ dependencies: { react: '^19.0.0', 'react-dom': '^19.0.0' } }, 0],
    [{ dependencies: { react: '^18.3.1' } }, 1],
    [{ devDependencies: { 'react-dom': '~17.0.2' }, dependencies: { react: '^19.0.0' } }, 1],
    [{ peerDependencies: { react: '^18.0.0 || ^19.0.0' } }, 1],
    [{ dependencies: { preact: '^10.19.0' } }, 1],
    [{ optionalDependencies: { 'react-dom': '^18.2.0' } }, 1],
    [{ dependencies: { react: '<19' } }, 1],
    [{ dependencies: { react: '>= 18.2 <20' } }, 1],
    [{ dependencies: { react: '18 - 19' } }, 1],
    [{ dependencies: { react: '18.2.0   -  19.0.0' } }, 1],
    [{ dependencies: { react: '19\t  - \t20' } }, 0],
    [{ dependencies: { react: '>=18.0.0 >=19.0.0' } }, 0],
    [{ dependencies: { react: '*' } }, 0],
    [{ dependencies: { react: 'latest' } }, 0],
    [{ dependencies: { react: 'catalog:' } }, 0],
    [{ dependencies: { lodash: '^4.17.21' } }, 0],
    [null, 0],
  ];
  for (const [manifest, expected] of projects)
    assert.equal(urlFindingsOf(source, manifest).length, expected, JSON.stringify(manifest));
});

test('jsx-javascript-url: Solid JSX renders javascript: URLs as written', () => {
  const link = 'export const View = () => <a href={location.hash.slice(1)}>Go</a>;';
  const solidImport = "import { createSignal } from 'solid-js';\n";
  const react19 = { dependencies: { react: '^19.0.0', 'react-dom': '^19.0.0' } };
  const cases: [string, object | null, number][] = [
    [link, { dependencies: { 'solid-js': '^1.9.0' } }, 1],
    [solidImport + link, react19, 1],
    [`/** @jsxImportSource solid-js */\n${link}`, null, 1],
    [link, { dependencies: { 'solid-js': '^1.9.0', react: '^19.0.0' } }, 0],
    [`/** @jsxImportSource react */\n${solidImport}${link}`, react19, 0],
  ];
  for (const [source, manifest, expected] of cases)
    assert.equal(urlFindingsOf(source, manifest).length, expected, source);
});

test('jsx-javascript-url: a changed package.json takes effect without restarting the process', () => {
  const source = `${reactHeader}export const View = () => <a href={location.hash.slice(1)}>Go</a>;`;
  withDiskProject(react18, (scan, writeManifest) => {
    assert.equal(scan('jsx-javascript-url', source).length, 1);
    writeManifest({ dependencies: { react: '^19.0.0', 'react-dom': '^19.0.0' } });
    assert.equal(scan('jsx-javascript-url', source).length, 0);
  });
});

test("next-image-any-remote-host: hostname '**' in images.remotePatterns is reported", () => {
  const sources = [
    "export default { images: { remotePatterns: [{ protocol: 'https', hostname: '**' }] } };",
    "const nextConfig = { reactStrictMode: true, images: { remotePatterns: [{ hostname: '**' }, { hostname: 'cdn.example.com' }] } };\nexport default nextConfig;",
  ];
  for (const source of sources) assert.equal(findingsOf('next-image-any-remote-host', source).length, 1, source);
});

test('next-image-any-remote-host: named hosts, subdomain patterns and other wildcards are clean', () => {
  const sources = [
    "export default { images: { remotePatterns: [{ protocol: 'https', hostname: 'cdn.example.com' }] } };",
    "export default { images: { remotePatterns: [{ hostname: '**.example.com' }] } };",
    "export default { images: { remotePatterns: [{ hostname: '*' }] } };",
    "export default { remotePatterns: [{ hostname: '**' }] };",
    "export const routes = [{ hostname: '**' }];",
  ];
  for (const source of sources) assert.equal(findingsOf('next-image-any-remote-host', source).length, 0, source);
});
