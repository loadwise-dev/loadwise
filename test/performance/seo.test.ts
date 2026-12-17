import assert from 'node:assert/strict';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { tempProject } from '../shared/temp-project.js';

const analyze =
  process.env.PERF_CHECK_TEST_NATIVE === '1'
    ? (await import('../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../lib/performance/projects.js')).analyzeSources;
const config = JSON.stringify({
  compilerOptions: { target: 'ES2022', jsx: 'react-jsx', types: [] },
  include: ['**/*.tsx'],
});
const nextPackage = '{"dependencies":{"next":"*","react":"*"}}';

// [file, line] of each finding of `ruleId`, sorted.
function findings(context: TestContext, files: Record<string, string>, ruleId: string, packageJson = nextPackage) {
  const root = tempProject(context, { 'tsconfig.json': config, 'package.json': packageJson, ...files });
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  return output.findings
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => ({
      at: [path.relative(root, finding.file ?? '').replaceAll('\\', '/'), finding.line] as const,
      contextual: Boolean(finding.contextualReason),
    }))
    .sort((left, right) => left.at.join().localeCompare(right.at.join()));
}

const plainPage = (name: string) => `export default function ${name}() {\n  return <h1>${name}</h1>;\n}\n`;
const plainLayout =
  'export default function Layout({ children }) {\n  return <html><body>{children}</body></html>;\n}\n';

test('next-missing-route-metadata reports pages with no title or description up the layout chain', (context) => {
  const found = findings(
    context,
    {
      'app/layout.tsx': plainLayout,
      'app/page.tsx': plainPage('Home'),
      'app/pricing/page.tsx': "export const metadata = { keywords: ['plans'] };\n" + plainPage('Pricing'),
      'app/blog/layout.tsx': "export const metadata = { description: 'Notes' };\n" + plainLayout,
      'app/blog/first/page.tsx': plainPage('First'),
      'app/about/page.tsx': "export const metadata = { title: 'About' };\n" + plainPage('About'),
      'app/shop/page.tsx': 'export async function generateMetadata() { return {}; }\n' + plainPage('Shop'),
      'app/shared/page.tsx': "export * from './seo';\n" + plainPage('Shared'),
      'app/imported/page.tsx':
        "import { pageMetadata } from './seo';\nexport const metadata = pageMetadata;\n" + plainPage('Imported'),
      'app/react-title/page.tsx': 'export default function Titled() {\n  return <><title>Titled</title><h1 /></>;\n}\n',
      'app/_parts/page.tsx': plainPage('Private'),
      'app/@modal/page.tsx': plainPage('Slot'),
      'app/feed/component.tsx': plainPage('NotARoute'),
    },
    'next-missing-route-metadata',
  );
  assert.deepEqual(found, [
    { at: ['app/page.tsx', 1], contextual: false },
    { at: ['app/pricing/page.tsx', 2], contextual: false },
  ]);
});

test('next-missing-route-metadata accepts a root layout title and ignores projects without Next', (context) => {
  const files = {
    'src/app/layout.tsx':
      "export const metadata = { title: { template: '%s | Site', default: 'Site' } };\n" + plainLayout,
    'src/app/docs/page.tsx': plainPage('Docs'),
  };
  assert.deepEqual(findings(context, files, 'next-missing-route-metadata'), []);
  const untitled = { 'app/page.tsx': plainPage('Home') };
  assert.deepEqual(findings(context, untitled, 'next-missing-route-metadata', '{}'), []);
  const headTitle = {
    'app/layout.tsx':
      'export default function Layout({ children }) {\n  return <html><head><title>Site</title></head><body>{children}</body></html>;\n}\n',
    'app/page.tsx': plainPage('Home'),
  };
  assert.deepEqual(findings(context, headTitle, 'next-missing-route-metadata'), []);
});

test('next-sitewide-noindex reports unconditional noindex in site-wide shells only', (context) => {
  const found = findings(
    context,
    {
      'app/layout.tsx': "export const metadata = { title: 'Site', robots: 'noindex, nofollow' };\n" + plainLayout,
      'app/private/layout.tsx': 'export const metadata = { robots: { index: false } };\n' + plainLayout,
      'pages/_app.tsx':
        'export default function App({ Component }) {\n  return <><meta name="googlebot" content="none" /><Component /></>;\n}\n',
      'pages/_document.tsx':
        'export default function Document() {\n  return <html><head>{process.env.STAGING === \'1\' ? <meta name="robots" content="noindex" /> : null}<meta name="robots" content="index" /></head></html>;\n}\n',
    },
    'next-sitewide-noindex',
  );
  assert.deepEqual(found, [
    { at: ['app/layout.tsx', 1], contextual: true },
    { at: ['pages/_app.tsx', 2], contextual: true },
  ]);
});

test('next-sitewide-noindex leaves environment-gated metadata alone', (context) => {
  const files = {
    'app/layout.tsx':
      "export const metadata = { robots: process.env.VERCEL_ENV === 'production' ? undefined : { index: false } };\n" +
      plainLayout,
  };
  assert.deepEqual(findings(context, files, 'next-sitewide-noindex'), []);
  const wholeObject = {
    'app/layout.tsx':
      "export const metadata = isPreview ? { robots: 'noindex' } : {};\ndeclare const isPreview: boolean;\n" +
      plainLayout,
  };
  assert.deepEqual(findings(context, wholeObject, 'next-sitewide-noindex'), []);
});

const clientPage = (body: string) => `'use client';
import { useEffect, useState } from 'react';
export default function Page() {
  const [items, setItems] = useState([]);
  const [loading, setLoading] = useState(true);
  useEffect(() => {
    ${body}
  }, []);
  return <ul data-loading={loading}>{items.map((item) => <li key={item}>{item}</li>)}</ul>;
}
`;

test('next-client-fetched-page-content reports rendered state filled by a fetch in useEffect', (context) => {
  const fetchItems = "fetch('/api/items').then((response) => response.json()).then((rows) => setItems(rows));";
  const found = findings(
    context,
    {
      'app/catalog/page.tsx': clientPage(fetchItems),
      'app/(shop)/deals/page.tsx': clientPage(fetchItems),
      'app/server/page.tsx': clientPage(fetchItems).replace("'use client';", ''),
      'app/(dashboard)/orders/page.tsx': clientPage(fetchItems),
      'app/settings/page.tsx': clientPage(fetchItems),
      'app/flags/page.tsx': clientPage("fetch('/api/ping').then(() => setLoading(false));"),
      'app/shadowed/page.tsx': clientPage(fetchItems).replace(
        'export default',
        'const fetch = (url: string) => Promise.resolve({ json: () => [url] });\nexport default',
      ),
      'pages/list.tsx': clientPage(fetchItems).replace("'use client';", ''),
      'pages/static.tsx':
        clientPage(fetchItems).replace("'use client';", '') +
        'export async function getStaticProps() { return { props: {} }; }\n',
      'pages/api/items.tsx': clientPage(fetchItems),
    },
    'next-client-fetched-page-content',
  );
  assert.deepEqual(found, [
    { at: ['app/(shop)/deals/page.tsx', 7], contextual: true },
    { at: ['app/catalog/page.tsx', 7], contextual: true },
    { at: ['pages/list.tsx', 7], contextual: true },
  ]);
});

const navigation = (handler: string, tag = 'button') => `import { useRouter } from 'next/navigation';
export function Nav() {
  const router = useRouter();
  return <${tag} onClick={${handler}}>Go</${tag}>;
}
`;

test('frontend-navigation-without-link reports handlers that only navigate to an internal path', (context) => {
  const found = findings(
    context,
    {
      'push.tsx': navigation("() => router.push('/pricing')"),
      'template.tsx': navigation('() => { router.push(`/items/${1}`); }', 'div'),
      'href.tsx': navigation("() => { window.location.href = '/help'; }"),
      'external.tsx': navigation("() => router.push('https://example.com')"),
      'protocol-relative.tsx': navigation("() => router.push('//cdn.example.com')"),
      'dynamic.tsx': navigation('() => router.push(target)').replace(
        'const router',
        'const target = "/x";\n  const router',
      ),
      'action.tsx': navigation("() => { track('nav'); router.push('/pricing'); }").replace(
        'export function',
        'declare function track(name: string): void;\nexport function',
      ),
      'refresh.tsx': navigation('() => router.refresh()'),
      'anchor.tsx': navigation("() => router.push('/pricing')", 'a'),
      'other-router.tsx': navigation("() => router.push('/pricing')").replace("'next/navigation'", "'./router'"),
    },
    'frontend-navigation-without-link',
  );
  assert.deepEqual(found, [
    { at: ['href.tsx', 4], contextual: false },
    { at: ['push.tsx', 4], contextual: false },
    { at: ['template.tsx', 4], contextual: false },
  ]);
});

const routerNavigation = (imports: string, setup: string, handler: string, tag = 'button') => `${imports}
export function Nav() {
  ${setup}
  return <${tag} onClick={${handler}}>Go</${tag}>;
}
`;

test('frontend-navigation-without-link reports Solid and Preact router navigation', (context) => {
  const solid = "import { useNavigate } from '@solidjs/router';";
  const iso = "import { useLocation } from 'preact-iso';";
  const files = {
    'solid.tsx': routerNavigation(solid, 'const navigate = useNavigate();', "() => navigate('/pricing')"),
    'solid-link.tsx': routerNavigation(
      "import { A, useNavigate } from '@solidjs/router';",
      'const navigate = useNavigate();',
      "() => navigate('/pricing')",
      'A',
    ),
    'solid-other.tsx': routerNavigation(
      "import { useNavigate } from './navigation';",
      'const navigate = useNavigate();',
      "() => navigate('/pricing')",
    ),
    'iso-destructured.tsx': routerNavigation(iso, 'const { route } = useLocation();', "() => route('/pricing')"),
    'iso-method.tsx': routerNavigation(iso, 'const location = useLocation();', "() => location.route('/pricing')"),
    'iso-back.tsx': routerNavigation(iso, 'const { back } = useLocation();', '() => back()'),
    'iso-renamed.tsx': routerNavigation(iso, 'const { url: route } = useLocation();', "() => route('/pricing')"),
    'iso-let.tsx': routerNavigation(iso, 'let { route } = useLocation();', "() => route('/pricing')"),
    'preact-router.tsx': routerNavigation("import { route } from 'preact-router';", '', "() => route('/pricing')"),
    'preact-router-link.tsx': routerNavigation(
      "import { Link, route } from 'preact-router';",
      '',
      "() => route('/pricing')",
      'Link',
    ),
    'local-route.tsx': routerNavigation('declare function route(path: string): void;', '', "() => route('/pricing')"),
  };
  assert.deepEqual(findings(context, files, 'frontend-navigation-without-link'), [
    { at: ['iso-destructured.tsx', 4], contextual: false },
    { at: ['iso-method.tsx', 4], contextual: false },
    { at: ['preact-router.tsx', 4], contextual: false },
    { at: ['solid.tsx', 4], contextual: false },
  ]);
  const root = tempProject(context, { 'tsconfig.json': config, 'package.json': nextPackage, ...files });
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  const messages = output.findings
    .filter((finding) => finding.ruleId === 'frontend-navigation-without-link')
    .map((finding) => `${path.basename(finding.file ?? '')} ${finding.message}`);
  assert.ok(messages.some((message) => message.startsWith('solid.tsx') && message.includes("<A href={'/pricing'}>")));
  assert.ok(
    messages.some((message) => message.startsWith('preact-router.tsx') && message.includes("<a href={'/pricing'}>")),
  );
});

test('next-sitewide-noindex reads whole robots directives, not values such as max-image-preview:none', (context) => {
  const files = {
    'app/layout.tsx': "export const metadata = { robots: 'index, follow, max-image-preview:none' };\n" + plainLayout,
    'pages/_app.tsx':
      'export default function App({ Component }) {\n  return <><meta name="robots" content="max-snippet:-1, max-image-preview:none" /><Component /></>;\n}\n',
    'pages/_document.tsx':
      'export default function Document() {\n  return <html><head><meta name="robots" content="index, NoIndex" /></head></html>;\n}\n',
  };
  assert.deepEqual(findings(context, files, 'next-sitewide-noindex'), [
    { at: ['pages/_document.tsx', 2], contextual: true },
  ]);
});

test('next-missing-route-metadata skips redirect-only and private pages', (context) => {
  const files = {
    'app/layout.tsx': plainLayout,
    'app/old/page.tsx':
      "import { redirect } from 'next/navigation';\nexport default function Old() {\n  redirect('/pricing');\n}\n",
    'app/(dashboard)/orders/page.tsx': plainPage('Orders'),
    'app/account/page.tsx': plainPage('Account'),
    'app/contact/page.tsx': plainPage('Contact'),
  };
  assert.deepEqual(findings(context, files, 'next-missing-route-metadata'), [
    { at: ['app/contact/page.tsx', 1], contextual: false },
  ]);
});

test('next-missing-route-metadata points a client page at a layout instead of a metadata export', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': config,
    'package.json': nextPackage,
    'app/layout.tsx': plainLayout,
    'app/client/page.tsx': "'use client';\n" + plainPage('Client'),
    'app/server/page.tsx': plainPage('Server'),
  });
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  const messages = new Map(
    output.findings
      .filter((finding) => finding.ruleId === 'next-missing-route-metadata')
      .map((finding) => [path.basename(path.dirname(finding.file ?? '')), finding.message]),
  );
  assert.match(messages.get('client') ?? '', /cannot export `metadata`: add a `layout`/);
  assert.doesNotMatch(messages.get('server') ?? '', /Client Component/);
  assert.match(messages.get('server') ?? '', /with a `title` and `description` here/);
});

test('next-client-fetched-page-content needs the setter to run with the GET response', (context) => {
  const found = findings(
    context,
    {
      'app/tracked/page.tsx': clientPage("setItems(window.location.hash); fetch('/api/track', { method: 'POST' });"),
      'app/before/page.tsx': clientPage("setItems(window.location.hash); fetch('/api/items');"),
      'app/posted/page.tsx': clientPage(
        "fetch('/api/items', { method: 'POST' }).then((response) => response.json()).then((rows) => setItems(rows));",
      ),
      'app/awaited/page.tsx': clientPage(
        "async function load() {\n      const response = await fetch('/api/items', { method: 'GET' });\n      const rows = await response.json();\n      setItems(rows);\n    }\n    void load();",
      ),
      'app/unrelated/page.tsx': clientPage(
        "async function load() {\n      const response = await fetch('/api/items');\n      console.log(response.ok);\n      setItems(window.location.hash);\n    }\n    void load();",
      ),
      'app/unrelated-callback/page.tsx': clientPage("fetch('/api/items').then(() => setItems(window.location.hash));"),
      'app/unrelated-chain/page.tsx': clientPage(
        "fetch('/api/items').then(() => window.location.hash).then((value) => setItems(value));",
      ),
      'app/accessor/page.tsx': clientPage(
        "fetch('/api/items', { get method() { return 'POST'; } }).then((response) => response.json()).then((rows) => setItems(rows));",
      ),
      'app/options/page.tsx': clientPage(
        "const options = { method: 'POST' };\n    fetch('/api/items', options).then((response) => response.json()).then((rows) => setItems(rows));",
      ),
      'app/shorthand/page.tsx': clientPage(
        "const method = 'POST';\n    fetch('/api/items', { method }).then((response) => response.json()).then((rows) => setItems(rows));",
      ),
      'app/deferred/page.tsx': clientPage("setItems([{ reload: async () => await fetch('/api/items') }]);"),
    },
    'next-client-fetched-page-content',
  );
  assert.deepEqual(found, [{ at: ['app/awaited/page.tsx', 8], contextual: true }]);
});

test('next-client-fetched-page-content counts a setter handed straight to then', (context) => {
  const found = findings(
    context,
    {
      'app/handed/page.tsx': clientPage("fetch('/api/items').then((response) => response.json()).then(setItems);"),
      'app/nested/page.tsx': clientPage("fetch('/api/items').then((response) => response.json().then(setItems));"),
      'app/unrelated/page.tsx': clientPage("fetch('/api/items').then(() => window.location.hash).then(setItems);"),
      'app/caught/page.tsx': clientPage("fetch('/api/items').catch(setItems);"),
    },
    'next-client-fetched-page-content',
  );
  assert.deepEqual(found, [
    { at: ['app/handed/page.tsx', 7], contextual: true },
    { at: ['app/nested/page.tsx', 7], contextual: true },
  ]);
});

test('next-client-fetched-page-content looks past a fetch that fills only unrendered state', (context) => {
  const page = `'use client';
import { useEffect, useState } from 'react';
export default function Page() {
  const [config, setConfig] = useState(null);
  const [items, setItems] = useState([]);
  useEffect(() => {
    fetch('/api/config').then((response) => response.json()).then((body) => setConfig(body));
    fetch('/api/items').then((response) => response.json()).then((rows) => setItems(rows));
  }, []);
  console.log(config);
  return <ul>{items.map((item) => <li key={item}>{item}</li>)}</ul>;
}
`;
  assert.deepEqual(findings(context, { 'app/page.tsx': page }, 'next-client-fetched-page-content'), [
    { at: ['app/page.tsx', 8], contextual: true },
  ]);
});

test('next-missing-route-metadata does not take an SVG title for the document title', (context) => {
  const files = {
    'app/layout.tsx':
      'export default function Layout({ children }) {\n  return <html><body><svg><title>Logo</title></svg>{children}</body></html>;\n}\n',
    'app/page.tsx': plainPage('Home'),
  };
  assert.deepEqual(findings(context, files, 'next-missing-route-metadata'), [
    { at: ['app/page.tsx', 1], contextual: false },
  ]);
});

test('frontend-navigation-without-link skips API targets and marks signed-in targets contextual', (context) => {
  const found = findings(
    context,
    {
      'download.tsx': navigation("() => { window.location.href = '/api/export?format=csv'; }"),
      'apis.tsx': navigation("() => router.push('/apis')"),
      'account.tsx': navigation("() => router.push('/account/settings')"),
      'dashboard.tsx': navigation('() => router.push(`/dashboard?tab=${1}`)'),
      'workspace.tsx': navigation('() => router.push(`/${slug}/settings/domains`)'),
      'pricing.tsx': navigation('() => router.push(`/${slug}/pricing`)'),
    },
    'frontend-navigation-without-link',
  );
  assert.deepEqual(found, [
    { at: ['account.tsx', 4], contextual: true },
    { at: ['apis.tsx', 4], contextual: false },
    { at: ['dashboard.tsx', 4], contextual: true },
    { at: ['pricing.tsx', 4], contextual: false },
    { at: ['workspace.tsx', 4], contextual: true },
  ]);
});

test('next-missing-route-metadata skips pages kept out of search with robots noindex', (context) => {
  const files = {
    'app/layout.tsx': plainLayout,
    'app/embed/page.tsx': 'export const metadata = { robots: { index: false, follow: false } };\n' + plainPage('Embed'),
    'app/preview/layout.tsx': "export const metadata = { robots: 'noindex' };\n" + plainLayout,
    'app/preview/draft/page.tsx': plainPage('Draft'),
    'app/indexed/page.tsx': 'export const metadata = { robots: { index: true } };\n' + plainPage('Indexed'),
  };
  assert.deepEqual(findings(context, files, 'next-missing-route-metadata'), [
    { at: ['app/indexed/page.tsx', 2], contextual: false },
  ]);
});

const fetchedPage = (state: string, effect: string) => `'use client';
import { useEffect, useState } from 'react';
export default function Page() {
  const [${state}, set${state[0].toUpperCase()}${state.slice(1)}] = useState(null);
  useEffect(() => {
    ${effect}
  }, []);
  return <p>{String(${state})}</p>;
}
`;

test('next-client-fetched-page-content skips error messages and per-visitor credentials', (context) => {
  const found = findings(
    context,
    {
      'app/caught/page.tsx': fetchedPage(
        'error',
        "async function load() {\n      try {\n        await fetch('/api/items');\n      } catch (failure) {\n        setError(failure.message);\n      }\n    }\n    void load();",
      ),
      'app/chained/page.tsx': fetchedPage(
        'error',
        "fetch('/api/items').catch((failure) => setError(failure.message));",
      ),
      'app/session/page.tsx': fetchedPage(
        'hmacSession',
        "fetch('/api/hmac').then((response) => response.json()).then((body) => setHmacSession(body));",
      ),
      'app/authors/page.tsx': fetchedPage(
        'authors',
        "fetch('/api/authors').then((response) => response.json()).then((body) => setAuthors(body));",
      ),
    },
    'next-client-fetched-page-content',
  );
  assert.deepEqual(found, [{ at: ['app/authors/page.tsx', 6], contextual: true }]);
});

test('frontend-render-blocking-script keeps preview-only scripts contextual', (context) => {
  const found = findings(
    context,
    {
      'pages/_document.tsx': `export default function Document() {
      return <head>
        {enabled && process.env.VERCEL_ENV === 'preview' && (<script src="/preview.js"/>)}
        {process.env.NODE_ENV !== 'production' && <script src="/dev.js"></script>}
        {process.env.NODE_ENV === 'production' && <script src="/prod.js"/>}
        {(enabled || process.env.VERCEL_ENV === 'preview') && <script src="/optional.js"/>}
      </head>;
    }`,
      'pages/shadow.tsx': `export default function Page(process) {
      return <head>{process.env.NODE_ENV === 'development' && <script src="/local.js"/>}</head>;
    }`,
    },
    'frontend-render-blocking-script',
  );
  assert.deepEqual(found, [
    { at: ['pages/_document.tsx', 3], contextual: true },
    { at: ['pages/_document.tsx', 4], contextual: true },
    { at: ['pages/_document.tsx', 5], contextual: false },
    { at: ['pages/_document.tsx', 6], contextual: false },
    { at: ['pages/shadow.tsx', 2], contextual: false },
  ]);
});

test('frontend-navigation-without-link distinguishes example packages from public examples routes', (context) => {
  const page = navigation("() => router.push('/pricing')");
  const found = findings(
    context,
    {
      'examples/package.json': nextPackage,
      'examples/src/pages/nav.tsx': page,
      'examples/basic/package.json': nextPackage,
      'examples/basic/src/pages/nav.tsx': page,
      'pages/examples/basic/nav.tsx': page,
    },
    'frontend-navigation-without-link',
  );
  assert.deepEqual(found, [
    { at: ['examples/basic/src/pages/nav.tsx', 4], contextual: true },
    { at: ['examples/src/pages/nav.tsx', 4], contextual: true },
    { at: ['pages/examples/basic/nav.tsx', 4], contextual: false },
  ]);
});

test('frontend-navigation-without-link marks navigation inside a dashboard or admin package contextual', (context) => {
  const found = findings(
    context,
    {
      'apps/dashboard/package.json': nextPackage,
      'apps/dashboard/nav.tsx': navigation("() => router.push('/orders')"),
      'apps/site/package.json': nextPackage,
      'apps/site/nav.tsx': navigation("() => router.push('/pricing')"),
    },
    'frontend-navigation-without-link',
  );
  assert.deepEqual(found, [
    { at: ['apps/dashboard/nav.tsx', 4], contextual: true },
    { at: ['apps/site/nav.tsx', 4], contextual: false },
  ]);
});
