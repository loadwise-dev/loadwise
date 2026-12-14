// The Next.js SEO and data rules' equivalents for Nuxt, SvelteKit and Angular.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { manifestDependencies, withSeoPackageInventory } from '../../lib/performance/frontend/seo/package-inventory.js';
import { tempProject } from '../shared/temp-project.js';
import { stripHtmlTags } from '../../lib/performance/frontend/seo/component-pages.js';

const analyze =
  process.env.PERF_CHECK_TEST_NATIVE === '1'
    ? (await import('../../lib/performance/engine/native.js')).analyzeNative
    : (await import('../../lib/performance/projects.js')).analyzeSources;
const config = JSON.stringify({
  compilerOptions: { target: 'ES2022', module: 'ESNext', lib: ['ES2022', 'DOM'], strict: false, types: [] },
  include: ['**/*.ts', '**/*.vue', '**/*.svelte'],
});
const nuxtPackage = '{"dependencies":{"nuxt":"*","vue":"*"}}';
const robotsPackage = '{"dependencies":{"nuxt":"*","vue":"*","@nuxtjs/robots":"*"}}';
const kitPackage = '{"devDependencies":{"@sveltejs/kit":"*","svelte":"*"}}';
const angularPackage = '{"dependencies":{"@angular/core":"*","@angular/router":"*"}}';
const contextualRules = new Set([
  'nuxt-client-fetched-page-content',
  'nuxt-fetch-waterfall',
  'nuxt-sitewide-noindex',
  'svelte-client-fetched-page-content',
  'svelte-load-fetch-waterfall',
]);

// [file, line] of each finding of `ruleId`, sorted.
function findings(context: TestContext, packageJson: string, files: Record<string, string>, ruleId: string) {
  const root = tempProject(context, { 'tsconfig.json': config, 'package.json': packageJson, ...files });
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  return output.findings
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => {
      if (contextualRules.has(ruleId)) assert.ok(finding.contextualReason, `${ruleId} must explain its context`);
      return [path.relative(root, finding.file ?? '').replaceAll('\\', '/'), finding.line] as const;
    })
    .sort((left, right) => left.join().localeCompare(right.join()));
}

const vuePage = (script: string, template = '<h1>Page</h1>') =>
  `<script setup lang="ts">\n${script}\n</script>\n\n<template>\n  ${template}\n</template>\n`;
const sveltePage = (script: string, markup = '<h1>Page</h1>') =>
  `<script lang="ts">\n${script}\n</script>\n\n${markup}\n`;

function findingsFromRepeatedScan(root: string, ruleId: string): number {
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  return output.findings.filter((finding) => finding.ruleId === ruleId).length;
}

test('framework discovery reads updated package dependencies on the next scan', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': config,
    'package.json': nuxtPackage,
    'pages/index.vue': vuePage("const label = 'Home';"),
  });
  const rule = 'nuxt-missing-route-metadata';
  assert.equal(findingsFromRepeatedScan(root, rule), 1);
  fs.writeFileSync(path.join(root, 'package.json'), '{"dependencies":{"vue":"*"}}');
  assert.equal(findingsFromRepeatedScan(root, rule), 0);
});

test('framework discovery finds a package manifest added between scans', (context) => {
  const root = tempProject(
    context,
    {
      'tsconfig.json': config,
      'nuxt.config.ts':
        "export default defineNuxtConfig({ modules: ['@nuxtjs/robots'], site: { indexable: false } });\n",
    },
    { isolate: false },
  );
  const rule = 'nuxt-sitewide-noindex';
  assert.equal(findingsFromRepeatedScan(root, rule), 0);
  fs.writeFileSync(path.join(root, 'package.json'), robotsPackage);
  assert.equal(findingsFromRepeatedScan(root, rule), 1);
});

test('framework discovery reads manifests larger than 1 MiB and symlinked manifests', (context) => {
  const largeManifest = JSON.stringify({
    dependencies: { nuxt: '*', vue: '*', '@nuxtjs/robots': '*' },
    description: 'x'.repeat(1_200_000),
  });
  const largeRoot = tempProject(context, {
    'tsconfig.json': config,
    'package.json': largeManifest,
    'nuxt.config.ts': "export default defineNuxtConfig({ modules: ['@nuxtjs/robots'], site: { indexable: false } });\n",
  });
  assert.equal(findingsFromRepeatedScan(largeRoot, 'nuxt-sitewide-noindex'), 1);

  const symlinkRoot = tempProject(
    context,
    {
      'tsconfig.json': config,
      'manifest.json': robotsPackage,
      'nuxt.config.ts':
        "export default defineNuxtConfig({ modules: ['@nuxtjs/robots'], site: { indexable: false } });\n",
    },
    { isolate: false },
  );
  try {
    fs.symlinkSync(path.join(symlinkRoot, 'manifest.json'), path.join(symlinkRoot, 'package.json'), 'file');
  } catch (error) {
    if (error instanceof Error && 'code' in error && error.code === 'EPERM') return;
    throw error;
  }
  assert.equal(findingsFromRepeatedScan(symlinkRoot, 'nuxt-sitewide-noindex'), 1);
});

test('nested framework scans observe catalog changes without changing the outer snapshot', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': config,
    'package.json': robotsPackage,
    'nuxt.config.ts': 'export default defineNuxtConfig({ site: { indexable: false } });',
  });
  const rule = 'nuxt-sitewide-noindex';
  withSeoPackageInventory(() => {
    assert.ok(manifestDependencies(root).has('@nuxtjs/robots'));
    fs.writeFileSync(path.join(root, 'package.json'), nuxtPackage);
    assert.equal(findingsFromRepeatedScan(root, rule), 0);
    assert.ok(manifestDependencies(root).has('@nuxtjs/robots'));
  });
  assert.equal(findingsFromRepeatedScan(root, rule), 0);
});

test('Nuxt reads only script blocks in a Vue shell omitted from the program', (context) => {
  const rule = 'nuxt-missing-route-metadata';
  const files = {
    'tsconfig.json': JSON.stringify({ ...JSON.parse(config), include: ['pages/**/*.vue'] }),
    'pages/index.vue': vuePage("const greeting = 'Hello';"),
  };
  const template = '<template><div>useHead({ title: "Example" })</div></template>';
  const script = '<script setup lang="ts">useHead({ title: "Site" });</script>';
  assert.deepEqual(findings(context, nuxtPackage, { ...files, 'app.vue': template }, rule), [['pages/index.vue', 2]]);
  assert.deepEqual(findings(context, nuxtPackage, { ...files, 'app.vue': template + script }, rule), []);
});

test('nuxt-missing-route-metadata reports pages with no title anywhere', (context) => {
  const files = {
    'pages/index.vue': vuePage("const greeting = 'Hello';", '<h1>{{ greeting }}</h1>'),
    'pages/about.vue': vuePage("useSeoMeta({ title: 'About', description: 'Who we are' });"),
    'pages/blog/[slug].vue': vuePage("definePageMeta({ title: 'Post' });"),
    'pages/docs.vue': vuePage("const section = 'docs';", '<Title>Docs</Title><p>{{ section }}</p>'),
    'pages/blog.vue': vuePage("const area = 'blog';", '<NuxtPage />'),
    'pages/dashboard/index.vue': vuePage("const area = 'private';"),
    'components/Card.vue': vuePage("const card = 'card';"),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [
    ['pages/blog/[slug].vue', 2],
    ['pages/index.vue', 2],
  ]);
});

test('nuxt-missing-route-metadata accepts a site-wide title and ignores projects without Nuxt', (context) => {
  const page = { 'pages/index.vue': vuePage("const greeting = 'Hello';") };
  const configTitle = {
    ...page,
    'nuxt.config.ts': "export default defineNuxtConfig({ app: { head: { titleTemplate: '%s | Shop' } } });\n",
  };
  assert.deepEqual(findings(context, nuxtPackage, configTitle, 'nuxt-missing-route-metadata'), []);
  const appTitle = { ...page, 'app.vue': vuePage("useHead({ titleTemplate: '%s | Shop' });", '<NuxtPage />') };
  assert.deepEqual(findings(context, nuxtPackage, appTitle, 'nuxt-missing-route-metadata'), []);
  const sharedDescription = { ...page, 'app.vue': vuePage("useSeoMeta({ description: 'Shop' });", '<NuxtPage />') };
  assert.deepEqual(findings(context, nuxtPackage, sharedDescription, 'nuxt-missing-route-metadata'), [
    ['pages/index.vue', 2],
  ]);
  const routeTitle = {
    'pages/index.vue': vuePage("definePageMeta({ title: 'Shop' });"),
    'layouts/default.vue': vuePage(
      'const route = useRoute();\nuseHead({ title: () => route.meta.title });',
      '<slot />',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, routeTitle, 'nuxt-missing-route-metadata'), []);
  const unrelatedTitle = {
    ...page,
    'nuxt.config.ts': "export default defineNuxtConfig({ runtimeConfig: { public: { title: 'Catalog' } } });\n",
    'layouts/marketing.vue': vuePage("useHead({ title: 'Marketing' });", '<slot />'),
    'pages/campaign.vue': vuePage("definePageMeta({ layout: 'marketing' });"),
  };
  assert.deepEqual(findings(context, nuxtPackage, unrelatedTitle, 'nuxt-missing-route-metadata'), [
    ['pages/index.vue', 2],
  ]);
  assert.deepEqual(findings(context, '{"dependencies":{"vue":"*"}}', page, 'nuxt-missing-route-metadata'), []);
});

test('nuxt-missing-route-metadata counts only active SEO modules and server-rendered plugins', (context) => {
  const page = { 'pages/index.vue': vuePage("const greeting = 'Hello';") };
  const inactive = {
    ...page,
    'nuxt.config.ts': "// modules: ['@nuxtjs/seo']\nexport default defineNuxtConfig({ modules: [] });\n",
    'plugins/title.client.ts': "useHead({ title: 'Browser title' });\n",
  };
  const inactiveOnly = {
    ...inactive,
    'nuxt.config.ts': "export default defineNuxtConfig({ runtimeConfig: { label: '@nuxtjs/seo' } });\n",
  };
  const configured = {
    ...page,
    'nuxt.config.ts': "export default defineNuxtConfig({ modules: [['@nuxtjs/seo', {}]] });\n",
  };
  const rule = 'nuxt-missing-route-metadata';
  assert.deepEqual(findings(context, nuxtPackage, inactive, rule), [['pages/index.vue', 2]]);
  assert.deepEqual(findings(context, nuxtPackage, inactiveOnly, rule), [['pages/index.vue', 2]]);
  assert.deepEqual(findings(context, nuxtPackage, configured, rule), []);
});

test('Nuxt selects one config file and does not use inactive settings', (context) => {
  const files = {
    'nuxt.config.js': 'module.exports = {};',
    'nuxt.config.ts': "export default defineNuxtConfig({ ssr: false, srcDir: 'legacy', modules: ['@nuxtjs/seo'] });",
    'pages/products.vue': vuePage(
      "const products = ref([]); onMounted(async () => { products.value = await $fetch('/api/products'); });",
      '<p>{{ products }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/products.vue', 2],
  ]);
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [['pages/products.vue', 2]]);
  for (const directory of ['resolveAppDirectory()', "'../elsewhere'"]) {
    const configured = {
      ...files,
      'nuxt.config.js': 'module.exports = { srcDir: ' + directory + ' };',
    };
    assert.deepEqual(findings(context, nuxtPackage, configured, 'nuxt-client-fetched-page-content'), []);
    assert.deepEqual(findings(context, nuxtPackage, configured, 'nuxt-missing-route-metadata'), []);
  }
});

test('Nuxt recognizes a configured app/pages directory and a default-imported SEO module', (context) => {
  const nested = {
    'nuxt.config.ts': "export default defineNuxtConfig({ srcDir: 'frontend', dir: { pages: 'app/pages' } });",
    'frontend/app/pages/products.vue': vuePage('const heading = "Products";'),
    'frontend/pages/inactive.vue': vuePage('const heading = "Inactive";'),
  };
  const rule = 'nuxt-missing-route-metadata';
  assert.deepEqual(findings(context, nuxtPackage, nested, rule), [['frontend/app/pages/products.vue', 2]]);
  const imported = {
    ...nested,
    'nuxt.config.ts':
      "import seo from '@nuxtjs/seo'; export default defineNuxtConfig({ srcDir: 'frontend', dir: { pages: 'app/pages' }, modules: [seo] });",
  };
  assert.deepEqual(findings(context, nuxtPackage, imported, rule), []);
  const ordinary = {
    ...nested,
    'nuxt.config.ts': "export default defineNuxtConfig({ srcDir: 'frontend' });",
  };
  assert.deepEqual(findings(context, nuxtPackage, ordinary, rule), [['frontend/pages/inactive.vue', 2]]);
});

test('Nuxt SEO rules recognize pages and shells in a declared source directory', (context) => {
  const project = {
    'nuxt.config.ts': "export default defineNuxtConfig({ srcDir: 'src/' });\n",
    'src/pages/shop.vue': vuePage(
      "const products = ref([]);\nonMounted(async () => {\n  products.value = await $fetch('/api/products');\n});",
      '<p>{{ products }}</p>',
    ),
    'pages/unused.vue': vuePage("const unused = 'Not in the source directory';"),
  };
  const metadata = 'nuxt-missing-route-metadata';
  assert.deepEqual(findings(context, nuxtPackage, project, metadata), [['src/pages/shop.vue', 2]]);
  assert.deepEqual(findings(context, nuxtPackage, project, 'nuxt-client-fetched-page-content'), [
    ['src/pages/shop.vue', 4],
  ]);
  const titled = {
    ...project,
    'src/app.vue': vuePage("useHead({ title: 'Shop' });", '<NuxtPage />'),
  };
  assert.deepEqual(findings(context, nuxtPackage, titled, metadata), []);
});

test('nuxt-client-fetched-page-content reports rendered refs filled in onMounted', (context) => {
  const files = {
    'pages/products.vue': vuePage(
      "const products = ref([]);\nonMounted(async () => {\n  products.value = await $fetch('/api/products');\n});",
      '<li v-for="product in products" :key="product.id">{{ product.name }}</li>',
    ),
    'pages/catalog.vue': vuePage(
      "import { onMounted, ref } from 'vue';\nconst items = ref([]);\nonMounted(() => {\n  fetch('/api/items').then((response) => response.json()).then((body) => { items.value = body; });\n});",
      '<p>{{ items.length }}</p>',
    ),
    'pages/tracked.vue': vuePage(
      "const views = ref(0);\nonMounted(async () => {\n  views.value = await $fetch('/api/views');\n});",
      '<p>Views</p>',
    ),
    'pages/posted.vue': vuePage(
      "const receipt = ref(null);\nonMounted(async () => {\n  receipt.value = await $fetch('/api/visit', { method: 'POST' });\n});",
      '<p>{{ receipt }}</p>',
    ),
    'pages/with-body.vue': vuePage(
      "const receipt = ref(null);\nonMounted(async () => {\n  receipt.value = await $fetch('/api/visit', { body: { flow: 'test' } });\n});",
      '<p>{{ receipt }}</p>',
    ),
    'pages/served.vue': vuePage("const { data: items } = await useFetch('/api/items');", '<p>{{ items }}</p>'),
    'pages/setup.vue': vuePage(
      "const products = ref([]);\nproducts.value = ['Staged item'];\nonMounted(async () => {\n  products.value = await $fetch('/api/products');\n});",
      '<p>{{ products }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/catalog.vue', 5],
    ['pages/products.vue', 4],
  ]);
  const spa = { ...files, 'nuxt.config.ts': 'export default defineNuxtConfig({ ssr: false });\n' };
  assert.deepEqual(findings(context, nuxtPackage, spa, 'nuxt-client-fetched-page-content'), []);
});

test('nuxt missing route metadata recognizes a renamed Nuxt import', (context) => {
  const files = {
    'pages/renamed.vue': vuePage("import { useHead as setHead } from '#imports';\nsetHead({ title: 'Renamed' });"),
    'pages/custom.vue': vuePage("import { useHead as setHead } from './helper';\nsetHead({ title: 'Custom' });"),
    'pages/shadowed.vue': vuePage("import { useHead } from './helper';\nuseHead({ title: 'Custom' });"),
    'pages/description.vue': vuePage("useSeoMeta({ description: 'Description only' });"),
    'pages/external-style.vue':
      '<style src="./site.css" />\n' + vuePage("const label = 'Styled';", '<p>{{ label }}</p>'),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [
    ['pages/custom.vue', 2],
    ['pages/description.vue', 2],
    ['pages/external-style.vue', 3],
    ['pages/shadowed.vue', 2],
  ]);
});

test('nuxt client-fetched page content ignores a discarded fetch result', (context) => {
  const files = {
    'pages/unrelated.vue': vuePage(
      "const items = ref([]);\nonMounted(async () => {\n  await fetch('/api/ping');\n  items.value = JSON.parse(localStorage.getItem('items') ?? '[]');\n});",
      '<p>{{ items.length }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), []);
});

test('Vue and Svelte events do not make fetched state render in the document', (context) => {
  const vueScript = "const items = ref([]);\nonMounted(async () => {\n  items.value = await $fetch('/api/items');\n});";
  const svelteScript =
    "import { onMount } from 'svelte';\nlet items = [];\nonMount(async () => {\n  items = await (await fetch('/api/items')).json();\n});";
  const nuxt = {
    'pages/events.vue': vuePage(vueScript, '<button v-on:click="inspect(items)">Inspect</button>'),
    'pages/bound-event.vue': vuePage(vueScript, '<button :onClick="() => inspect(items)">Inspect</button>'),
    'pages/long-event.vue': vuePage(vueScript, '<button v-bind:onClick="() => inspect(items)">Inspect</button>'),
    'pages/bound-content.vue': vuePage(vueScript, '<Panel :online="items" />'),
    'pages/content.vue': vuePage(vueScript, '<button v-on:click="inspect(items)">{{ items.length }}</button>'),
  };
  const svelte = {
    'src/routes/events/+page.svelte': sveltePage(
      svelteScript,
      '<button on:click={() => inspect(items)}>Inspect</button>',
    ),
    'src/routes/spread-events/+page.svelte': sveltePage(
      svelteScript,
      '<button {...{ onclick: () => inspect(items) }}>Inspect</button>',
    ),
    'src/routes/spread-with-prop/+page.svelte': sveltePage(
      svelteScript,
      '<button {...{ onclick: () => inspect(items), title: items.length }}>Inspect</button>',
    ),
    'src/routes/prop/+page.svelte': sveltePage(svelteScript, '<Panel online={items} />'),
    'src/routes/upper-prop/+page.svelte': sveltePage(svelteScript, '<Panel OnData={items} />'),
    'src/routes/modern/+page.svelte': sveltePage(
      svelteScript,
      '<button onclick={() => { if (items.length > 1) inspect(items); }}>Inspect</button>',
    ),
    'src/routes/content/+page.svelte': sveltePage(
      svelteScript,
      '<button onclick={() => inspect(items)}>{items.length}</button>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, nuxt, 'nuxt-client-fetched-page-content'), [
    ['pages/bound-content.vue', 4],
    ['pages/content.vue', 4],
  ]);
  assert.deepEqual(findings(context, kitPackage, svelte, 'svelte-client-fetched-page-content'), [
    ['src/routes/content/+page.svelte', 5],
    ['src/routes/prop/+page.svelte', 5],
    ['src/routes/spread-with-prop/+page.svelte', 5],
    ['src/routes/upper-prop/+page.svelte', 5],
  ]);
});

test('nuxt client-fetched page content reads only the actual top-level SSR option', (context) => {
  const page = {
    'pages/shop.vue': vuePage(
      "const products = ref([]);\nonMounted(async () => {\n  products.value = await $fetch('/api/products');\n});",
      '<p>{{ products }}</p>',
    ),
  };
  const defaultSsr = {
    ...page,
    'nuxt.config.ts':
      'export default defineNuxtConfig({ runtimeConfig: { public: { ssr: false } } });\n// ssr: false\n',
  };
  const disabledSsr = {
    ...page,
    'nuxt.config.ts': 'export default defineNuxtConfig({ ssr: (false as const) });\n',
  };
  const rule = 'nuxt-client-fetched-page-content';
  assert.deepEqual(findings(context, nuxtPackage, defaultSsr, rule), [['pages/shop.vue', 4]]);
  assert.deepEqual(findings(context, nuxtPackage, disabledSsr, rule), []);
});

test('nuxt-fetch-waterfall reports independent awaited data calls in a row', (context) => {
  const files = {
    'pages/home.vue': vuePage(
      "const { data: posts } = await useFetch('/api/posts');\nconst { data: tags } = await useFetch('/api/tags');",
    ),
    'pages/post.vue': vuePage(
      "const { data: post } = await useFetch('/api/post');\nconst { data: author } = await useFetch(() => `/api/authors/${post.value.authorId}`);",
    ),
    'pages/lazy.vue': vuePage(
      "const { data: posts } = await useFetch('/api/posts');\nconst { data: tags } = await useFetch('/api/tags', { lazy: true });",
    ),
    'pages/defaults.vue': vuePage(
      "const posts = await useFetch('/api/posts');\nconst tags = await useFetch('/api/tags', { 'lazy': false, server: true, immediate: true });",
    ),
    'pages/together.vue': vuePage(
      "const [{ data: posts }, { data: tags }] = await Promise.all([useFetch('/api/posts'), useFetch('/api/tags')]);",
    ),
    'pages/mutations.vue': vuePage(
      "const first = await useFetch('/api/change', { method: 'POST' });\nconst second = await useFetch('/api/update', { method: 'PATCH' });",
    ),
    'pages/async-reads.vue': vuePage(
      "const first = await useAsyncData('products', () => $fetch('/api/products'));\nconst second = await useAsyncData('tags', async () => { return await $fetch('/api/tags'); });",
    ),
    'pages/async-writes.vue': vuePage(
      "const first = await useAsyncData('create', () => $fetch('/api/create', { method: 'POST' }));\nconst second = await useAsyncData('update', () => $fetch('/api/update', { method: 'PATCH' }));",
    ),
    'pages/vueuse.vue': vuePage(
      "import { useFetch } from '@vueuse/core';\nconst first = await useFetch('/api/posts');\nconst second = await useFetch('/api/tags');",
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-fetch-waterfall'), [
    ['pages/async-reads.vue', 3],
    ['pages/defaults.vue', 3],
    ['pages/home.vue', 3],
  ]);
});

test('nuxt-sitewide-noindex reports unconditional noindex in nuxt.config only', (context) => {
  const config = `export default defineNuxtConfig({
  modules: ['@nuxtjs/robots'],
  app: { head: { meta: [{ name: 'robots', content: 'noindex, nofollow' }, { name: 'viewport', content: 'width=device-width' }] } },
  routeRules: { '/**': { robots: false }, '/admin/**': { robots: false } },
  site: { indexable: process.env.NUXT_ENV === 'production' },
});
`;
  assert.deepEqual(findings(context, robotsPackage, { 'nuxt.config.ts': config }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 3],
    ['nuxt.config.ts', 4],
  ]);
  // Without a robots module, route-rule robots and `site.indexable` change nothing.
  assert.deepEqual(findings(context, nuxtPackage, { 'nuxt.config.ts': config }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 3],
  ]);
  const inactiveRobots = `export default defineNuxtConfig({
  app: { head: { meta: [{ name: 'robots', content: 'noindex, nofollow' }] } },
  routeRules: { '/**': { robots: false } },
  site: { indexable: false },
});
`;
  assert.deepEqual(findings(context, robotsPackage, { 'nuxt.config.ts': inactiveRobots }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 2],
  ]);
  const gated = `const staging = process.env.NUXT_ENV !== 'production';
export default defineNuxtConfig({
  app: { head: { meta: staging ? [{ name: 'robots', content: 'noindex' }] : [] } },
  site: { indexable: true },
});
`;
  assert.deepEqual(findings(context, nuxtPackage, { 'nuxt.config.ts': gated }, 'nuxt-sitewide-noindex'), []);
  const schema =
    "export default defineNuxtConfig({ $schema: './config.schema.json', modules: ['@nuxtjs/robots'], site: { indexable: false } });\n";
  assert.deepEqual(findings(context, robotsPackage, { 'nuxt.config.ts': schema }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 1],
  ]);
  const productionNoindex = `export default defineNuxtConfig({
  app: { head: { meta: [{ name: 'robots', content: 'noindex' }] } },
  $production: { app: { head: { meta: [{ name: 'robots', content: 'noindex, nofollow' }] } } },
});
`;
  assert.deepEqual(findings(context, nuxtPackage, { 'nuxt.config.ts': productionNoindex }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 2],
  ]);
});

test('svelte-missing-route-metadata reports pages with no <svelte:head> title up the layout chain', (context) => {
  const files = {
    'src/routes/+page.svelte': sveltePage("let name = 'Home';", '<h1>{name}</h1>'),
    'src/routes/about/+page.svelte': sveltePage(
      "let name = 'About';",
      '<svelte:head><title>About</title></svelte:head>\n<h1>{name}</h1>',
    ),
    'src/routes/blog/+layout.svelte': '<svelte:head><title>Blog</title></svelte:head>\n<slot />\n',
    'src/routes/blog/[slug]/+page.svelte': sveltePage("let name = 'Post';"),
    'src/routes/shop/+page.svelte': sveltePage("import Seo from '$lib/Seo.svelte';", '<Seo title="Shop" />'),
    'src/routes/archive/+page.svelte': sveltePage(
      "import Header from '$lib/Header.svelte';",
      '<!-- <PageHead /> -->\n<style>h1 { color: red; }</style>\n<Header /><TitleCard /><h1>Archive</h1>',
    ),
    'src/routes/news/+page.svelte': sveltePage(
      "import SEOHead from '$lib/SEOHead.svelte';",
      '<SEOHead title="News" />',
    ),
    'src/routes/comments/+page.svelte': sveltePage(
      "let section = 'Comments';",
      '<!-- markup comment --!><svelte:head><title>Comments</title></svelte:head><h1>{section}</h1>',
    ),
    'src/routes/(app)/settings/+page.svelte': sveltePage("let name = 'Settings';"),
    'src/lib/Card.svelte': sveltePage("let name = 'Card';"),
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-missing-route-metadata'), [
    ['src/routes/+page.svelte', 2],
    ['src/routes/archive/+page.svelte', 2],
  ]);
  assert.deepEqual(findings(context, '{"devDependencies":{"svelte":"*"}}', files, 'svelte-missing-route-metadata'), []);
});

test('svelte-client-fetched-page-content reports rendered state filled in onMount', (context) => {
  const files = {
    'src/routes/posts/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet posts = [];\nonMount(async () => {\n  const response = await fetch('/api/posts');\n  posts = await response.json();\n});",
      '{#each posts as post}<p>{post.title}</p>{/each}',
    ),
    'src/routes/loaded/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data;\nlet posts = [];\nonMount(async () => {\n  const response = await fetch('/api/posts');\n  posts = await response.json();\n});",
      '<h1>{data.title}</h1>{#each posts as post}<p>{post.title}</p>{/each}',
    ),
    'src/routes/loaded/+page.ts': "export const load = async () => ({ title: 'Loaded' });\n",
    'src/routes/live-count/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data;\nlet comments = [];\nonMount(async () => {\n  comments = await (await fetch('/api/comments')).json();\n});",
      '<h1>{data.title}</h1><aside>{comments.length} comments</aside>',
    ),
    'src/routes/live-count/+page.ts': "export const load = async () => ({ title: 'Loaded' });\n",
    'src/routes/local-data/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nconst data = { title: 'Page' };\nlet comments = [];\nonMount(async () => {\n  comments = await (await fetch('/api/comments')).json();\n});",
      '<h1>{data.title}</h1><aside>{comments.length} comments</aside>',
    ),
    'src/routes/pushed/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet posts = $state([]);\nonMount(async () => {\n  posts.push(...await (await fetch('/api/posts')).json());\n});",
      '<p>{posts}</p>',
    ),
    'src/routes/legacy-push/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet posts = [];\nonMount(async () => {\n  posts.push(...await (await fetch('/api/posts')).json());\n});",
      '<p>{posts}</p>',
    ),
    'src/routes/reactive/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data;\nlet posts = [];\n$: posts = data.posts;\nonMount(async () => {\n  posts = await (await fetch('/api/posts')).json();\n});",
      '<p>{posts}</p>',
    ),
    'src/routes/reactive/+page.server.ts': "export const load = () => ({ posts: ['A post'] });",
    'src/routes/loaded-client/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet posts = [];\nonMount(async () => {\n  posts = await (await fetch('/api/posts')).json();\n});",
      '{#each posts as post}<p>{post.title}</p>{/each}',
    ),
    'src/routes/loaded-client/+page.ts': 'export const ssr = false;\n',
    'src/routes/prefilled/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data;\nlet posts = data.posts;\nonMount(async () => {\n  posts = await (await fetch('/api/posts')).json();\n});",
      '{#each posts as post}<p>{post.title}</p>{/each}',
    ),
    'src/routes/prefilled/+page.ts': "export const load = async () => ({ posts: [{ title: 'Served post' }] });\n",
    'src/routes/setup/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet posts = [];\nposts = ['Staged post'];\nonMount(async () => {\n  posts = await (await fetch('/api/posts')).json();\n});",
      '<p>{posts}</p>',
    ),
    'src/routes/status/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet loading = true;\nonMount(async () => {\n  await fetch('/api/ping');\n  loading = false;\n});",
      '{#if loading}<p>Loading</p>{/if}',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-client-fetched-page-content'), [
    ['src/routes/loaded/+page.svelte', 6],
    ['src/routes/local-data/+page.svelte', 6],
    ['src/routes/posts/+page.svelte', 5],
    ['src/routes/pushed/+page.svelte', 5],
  ]);
});

test('svelte client-fetched page content respects exported SSR booleans from the nearest route', (context) => {
  const page = sveltePage(
    "import { onMount } from 'svelte';\nlet posts = [];\nonMount(async () => {\n  posts = await (await fetch('/api/posts')).json();\n});",
    '<p>{posts}</p>',
  );
  const files = {
    'src/routes/default/+page.svelte': page,
    'src/routes/default/+page.ts': "// export const ssr = false;\nexport const label = 'export const ssr = false';\n",
    'src/routes/spa/+layout.ts': 'export const ssr: boolean = (false);\n',
    'src/routes/spa/+page.svelte': page,
    'src/routes/spa/restored/+page.svelte': page,
    'src/routes/spa/restored/+page.server.ts': 'export const ssr = false;\n',
    'src/routes/spa/restored/+page.ts': 'export const ssr = true;\n',
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-client-fetched-page-content'), [
    ['src/routes/default/+page.svelte', 5],
    ['src/routes/spa/restored/+page.svelte', 5],
  ]);
});

test('svelte-load-fetch-waterfall reports independent sequential fetches in load', (context) => {
  const files = {
    'src/routes/+page.ts':
      "export async function load({ fetch }) {\n  const posts = await fetch('/api/posts');\n  const tags = await fetch('/api/tags');\n  return { posts: await posts.json(), tags: await tags.json() };\n}\n",
    'src/routes/post/+page.server.ts':
      "export const load = async (event) => {\n  const post = await event.fetch('/api/post');\n  const body = await post.json();\n  const author = await event.fetch(`/api/authors/${body.authorId}`);\n  return { body, author: await author.json() };\n};\n",
    'src/routes/alias/+page.ts':
      "async function loadPosts({ fetch }) {\n  const posts = await fetch('/api/posts');\n  const tags = await fetch('/api/tags');\n  return { posts, tags };\n}\nexport { loadPosts as load };\n",
    'src/routes/variable/+page.ts':
      "export const load = async ({ fetch }) => {\n  const posts = await fetch('/api/posts');\n  const tags = await fetch('/api/tags');\n  return { posts, tags };\n};\n",
    'src/lib/client.ts':
      "export async function load({ fetch }) {\n  const posts = await fetch('/api/posts');\n  const tags = await fetch('/api/tags');\n  return [posts, tags];\n}\n",
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-load-fetch-waterfall'), [
    ['src/routes/+page.ts', 3],
    ['src/routes/alias/+page.ts', 3],
    ['src/routes/variable/+page.ts', 3],
  ]);
  // SvelteKit runs only the exported `load`; a top-level helper of the same name is never a route's load.
  const helper = {
    'src/routes/+page.ts': files['src/routes/+page.ts'].replace('export async function', 'async function'),
  };
  assert.deepEqual(findings(context, kitPackage, helper, 'svelte-load-fetch-waterfall'), []);
});

test('angular-route-missing-title reports untitled page routes in a titled table', (context) => {
  const files = {
    'src/app/app.routes.ts': `import { Routes } from '@angular/router';
import { HomeComponent, PricingComponent, AdminComponent, DocsComponent, GuideComponent } from './pages';

export const routes: Routes = [
  { path: '', component: HomeComponent, title: 'Home' },
  { path: 'pricing', component: PricingComponent },
  { path: 'admin', component: AdminComponent },
  { path: 'docs', title: 'Docs', children: [{ path: 'guide', component: GuideComponent }] },
  { path: 'old', redirectTo: 'pricing' },
  { path: '**', component: DocsComponent },
];
`,
    'src/app/untitled.routes.ts': `import { Routes } from '@angular/router';
import { HomeComponent } from './pages';

export const untitled: Routes = [{ path: '', component: HomeComponent }];
`,
    'src/app/pages.ts':
      'export class HomeComponent {}\nexport class PricingComponent {}\nexport class AdminComponent {}\nexport class DocsComponent {}\nexport class GuideComponent {}\n',
  };
  assert.deepEqual(findings(context, angularPackage, files, 'angular-route-missing-title'), [
    ['src/app/app.routes.ts', 6],
  ]);
});

test('angular-route-missing-title treats a statically undefined title as missing', (context) => {
  const files = {
    'app.routes.ts': `import { Routes } from '@angular/router';
declare const Page: any;
const noTitle = undefined;
export const routes: Routes = [
  { path: '', component: Page, title: 'Home' },
  { path: 'pricing', component: Page, title: undefined },
  { path: 'docs', title: noTitle, children: [{ path: 'guide', component: Page }] },
  { path: 'help', title: 'Help', children: [{ path: 'faq', component: Page, title: undefined }] },
];`,
    'untitled.routes.ts': `import { Routes } from '@angular/router';
declare const Page: any;
export const routes: Routes = [
  { path: '', component: Page, title: void 0 },
  { path: 'about', component: Page },
];`,
  };
  assert.deepEqual(findings(context, angularPackage, files, 'angular-route-missing-title'), [
    ['app.routes.ts', 6],
    ['app.routes.ts', 7],
  ]);
});

test('nuxt client content follows conditional values but skips conditions and uncalled helpers', (context) => {
  const files = {
    'pages/condition.vue': vuePage(
      "const products = ref([]); onMounted(async () => { products.value = (await $fetch('/api/check')) ? first : second; });",
      '<p>{{ products }}</p>',
    ),
    'pages/uncalled.vue': vuePage(
      "const products = ref([]); onMounted(() => { async function populate() { products.value = await $fetch('/api/products'); } });",
      '<p>{{ products }}</p>',
    ),
    'pages/pushed.vue': vuePage(
      "const products = ref([]); onMounted(async () => { products.value.push(...await $fetch('/api/products')); });",
      '<p>{{ products }}</p>',
    ),
    'pages/selected.vue': vuePage(
      "const products = ref([]); onMounted(async () => { products.value = preferred ? await $fetch('/api/products') : second; });",
      '<p>{{ products }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/pushed.vue', 2],
    ['pages/selected.vue', 2],
  ]);
});

test('nuxt rules skip titles from parent pages, prefilled refs, string literals and unknown options', (context) => {
  const files = {
    'pages/shop.vue': vuePage("useHead({ title: 'Shop' });", '<NuxtPage />'),
    'pages/shop/item.vue': vuePage("const item = 'Item';", '<h1>{{ item }}</h1>'),
    'pages/prefilled.vue': vuePage(
      "const products = ref(await $fetch('/api/products'));\nonMounted(async () => {\n  products.value = await $fetch('/api/products');\n});",
      '<p>{{ products }}</p>',
    ),
    'pages/posted.vue': vuePage(
      "const options = { method: 'POST' };\nconst receipt = ref(null);\nonMounted(async () => {\n  receipt.value = await $fetch('/api/visit', options);\n});",
      '<p>{{ receipt }}</p>',
    ),
    'pages/quoted.vue': vuePage(
      "const items = ref([]);\nonMounted(async () => {\n  items.value = await $fetch('/api/items');\n});",
      "<p>{{ 'items' }}</p>",
    ),
    'pages/factory.vue': vuePage(
      "const optionsFactory = () => ({ server: false });\nconst { data: posts } = await useFetch('/api/posts');\nconst { data: tags } = await useFetch('/api/tags', optionsFactory());",
    ),
    'pages/quoted-lazy.vue': vuePage(
      "const { data: posts } = await useFetch('/api/posts');\nconst { data: tags } = await useFetch('/api/tags', { 'lazy': true });",
    ),
    'pages/written.vue': vuePage(
      "let authorId;\nconst { data: post } = await useFetch('/api/post');\nauthorId = post.value.authorId;\nconst { data: author } = await useFetch(() => `/api/authors/${authorId}`);",
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [
    ['pages/factory.vue', 2],
    ['pages/posted.vue', 2],
    ['pages/prefilled.vue', 2],
    ['pages/quoted-lazy.vue', 2],
    ['pages/quoted.vue', 2],
    ['pages/written.vue', 2],
  ]);
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), []);
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-fetch-waterfall'), []);
});

test('nuxt-sitewide-noindex skips settings an environment override sets again', (context) => {
  const config = `export default defineNuxtConfig({
  modules: ['@nuxtjs/robots'],
  site: { indexable: false },
  routeRules: { '/**': { robots: false } },
  $production: { site: { indexable: true } },
});
`;
  assert.deepEqual(findings(context, robotsPackage, { 'nuxt.config.ts': config }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 4],
  ]);
  const otherKey = `export default defineNuxtConfig({
  modules: ['@nuxtjs/robots'],
  site: { indexable: false },
  $production: { site: { url: 'https://shop.example' } },
});
`;
  assert.deepEqual(findings(context, robotsPackage, { 'nuxt.config.ts': otherKey }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 3],
  ]);
  const narrowerOverrides = `export default defineNuxtConfig({
  modules: ['@nuxtjs/robots'],
  site: { indexable: false },
  routeRules: { '/**': { robots: false } },
  $development: { site: { indexable: true } },
  $production: { routeRules: { '/admin': { robots: true } } },
});
`;
  assert.deepEqual(findings(context, robotsPackage, { 'nuxt.config.ts': narrowerOverrides }, 'nuxt-sitewide-noindex'), [
    ['nuxt.config.ts', 3],
    ['nuxt.config.ts', 4],
  ]);
});

test('svelte rules accept an app.html title and skip state that starts with content', (context) => {
  const files = {
    'src/app.html':
      '<!doctype html><html><head><title>Shop</title>%sveltekit.head%</head><body>%sveltekit.body%</body></html>\n',
    'src/routes/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data;\nlet posts = data.posts;\nonMount(async () => {\n  const response = await fetch('/api/posts');\n  posts = await response.json();\n});",
      '{#each posts as post}<p>{post.title}</p>{/each}',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-missing-route-metadata'), []);
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-client-fetched-page-content'), []);
});

test('angular-route-missing-title skips data titles and child tables a titled parent uses', (context) => {
  const files = {
    'src/app/app.routes.ts': `import { Routes } from '@angular/router';
import { HomeComponent, PricingComponent, AdminComponent, UsersComponent } from './pages';

const adminRoutes: Routes = [
  { path: '', component: AdminComponent, title: 'Admin' },
  { path: 'users', component: UsersComponent },
];

const publicRoutes: Routes = [
  { path: 'guide', component: UsersComponent },
];

export const routes: Routes = [
  { path: '', component: HomeComponent, title: 'Home' },
  { path: 'pricing', component: PricingComponent, data: { pageTitle: 'Pricing' } },
  { path: 'admin', title: 'Admin', children: adminRoutes },
  { path: 'docs', children: publicRoutes },
];
`,
    'src/app/pages.ts':
      'export class HomeComponent {}\nexport class PricingComponent {}\nexport class AdminComponent {}\nexport class UsersComponent {}\n',
    'src/app/redirect.routes.ts': `import { Routes } from '@angular/router';
import { HomeComponent, AdminComponent } from './pages';
export const redirectRoutes: Routes = [
  { path: '', component: HomeComponent },
  { path: 'old', redirectTo: '/', title: 'Old' },
  { path: 'admin', component: AdminComponent, title: 'Admin' },
];
`,
  };
  assert.deepEqual(findings(context, angularPackage, files, 'angular-route-missing-title'), [
    ['src/app/app.routes.ts', 10],
  ]);
});

test('nuxt-sitewide-noindex keeps reporting on non-robots or dynamic production overrides', (context) => {
  const files = {
    'nuxt.config.ts': `export default defineNuxtConfig({
  app: { head: { meta: [{ name: 'robots', content: 'noindex' }] } },
  $production: { app: { head: { meta: [{ name: 'description', content: 'Prod' }] } } },
});`,
    'apps/dyn/package.json': JSON.stringify({ dependencies: { nuxt: '^3.13.0', '@nuxtjs/robots': '^4.0.0' } }),
    'apps/dyn/nuxt.config.ts': `declare const prodSite: any;
export default defineNuxtConfig({
  modules: ['@nuxtjs/robots'],
  site: { indexable: false },
  $production: { site: prodSite },
});`,
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-sitewide-noindex'), [
    ['apps/dyn/nuxt.config.ts', 4],
    ['nuxt.config.ts', 2],
  ]);
});

test('nuxt metadata rejects titleless useContentHead, comments, client plugins, and uncalled helpers', (context) => {
  const files = {
    'nuxt.config.ts': `// modules: ['@nuxtjs/seo']
export default defineNuxtConfig({});`,
    'plugins/title.client.ts': `export default () => { useHead({ title: 'Client only' }); };`,
    'pages/content-head.vue': vuePage("useContentHead({ description: 'Only desc' });", '<p>hi</p>'),
    'pages/uncalled.vue': vuePage("function unused() { useHead({ title: 'Never' }); }", '<p>hi</p>'),
    'pages/empty.vue': vuePage("useHead({ title: '' });", '<p>hi</p>'),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [
    ['pages/content-head.vue', 2],
    ['pages/empty.vue', 2],
    ['pages/uncalled.vue', 2],
  ]);
});

test('nuxt client fetch scopes routeRules SSR, supports expression hooks, and ignores shadowed locals and opaque awaits', (context) => {
  const files = {
    'nuxt.config.ts': `export default defineNuxtConfig({
  routeRules: { '/admin/**': { ssr: false } },
});`,
    'pages/about.vue': vuePage(
      "const items = ref([]); onMounted(() => fetch('/api/items').then((r) => r.json()).then((d) => (items.value = d)));",
      '<p>{{ items }}</p>',
    ),
    'pages/shadowed.vue': vuePage(
      "const items = ref([]); onMounted(async () => { const items = { value: [] as unknown[] }; items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
    'pages/opaque.vue': vuePage(
      "declare function track(p: Promise<unknown>): Promise<unknown>; const items = ref([]); onMounted(async () => { items.value = await track(fetch('/api/items')); });",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [['pages/about.vue', 2]]);
});

test('SvelteKit load re-exports use program bindings behind JavaScript specifiers', (context) => {
  const files = {
    'src/routes/blog/helper.ts': `export async function load({ fetch }: any) {
      const first = await fetch('/api/a');
      const second = await fetch('/api/b');
      return { first, second };
    }`,
    'src/routes/blog/+page.ts': "export { load } from './helper.js';",
    'src/routes/news/helper.mts': `export async function load(event: any) {
      const first = await event.fetch('/api/a');
      const second = await event.fetch('/api/b');
      return { first, second };
    }`,
    'src/routes/news/+page.ts': "export { load } from './helper.mjs';",
    'src/routes/other/+page.ts': "export { load } from './absent.js';",
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-load-fetch-waterfall'), [
    ['src/routes/blog/+page.ts', 1],
    ['src/routes/news/+page.ts', 1],
  ]);
});

test('sveltekit ignores commented app.html title and follows re-exported load functions', (context) => {
  const files = {
    'src/app.html': '<html><head><!-- <title>Commented</title> --></head><body>%sveltekit.body%</body></html>',
    'src/routes/about/+page.svelte': sveltePage('export const title = "About";', '<h1>About</h1>'),
    'src/routes/blog/helper.ts': `export async function load({ fetch }: any) {
  const a = await fetch('/api/a');
  const b = await fetch('/api/b');
  return { a, b };
}`,
    'src/routes/blog/+page.ts': `export { load } from './helper';`,
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-missing-route-metadata'), [
    ['src/routes/about/+page.svelte', 2],
  ]);
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-load-fetch-waterfall'), [
    ['src/routes/blog/+page.ts', 1],
  ]);
});

test('Nuxt supports custom dir options, CJS/YAML configs, and client-mode plugins', (context) => {
  const customDir = {
    'nuxt.config.cjs': "module.exports = { dir: { pages: 'views', plugins: 'boot', layouts: 'shells' } };",
    'views/home.vue': vuePage('const heading = "Home";'),
    'views/feed.vue': vuePage(
      "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, customDir, 'nuxt-missing-route-metadata'), [
    ['views/feed.vue', 2],
    ['views/home.vue', 2],
  ]);
  assert.deepEqual(findings(context, nuxtPackage, customDir, 'nuxt-client-fetched-page-content'), [
    ['views/feed.vue', 2],
  ]);

  const withCustomShells = {
    ...customDir,
    'shells/default.vue': vuePage("useHead({ title: 'Site' });", '<slot />'),
  };
  assert.deepEqual(findings(context, nuxtPackage, withCustomShells, 'nuxt-missing-route-metadata'), []);

  const withClientModePlugin = {
    'nuxt.config.yaml': "plugins:\n  - src: '~/plugins/title'\n    mode: client\n",
    'plugins/title.ts': "useHead({ title: 'Client Only' });",
    'pages/home.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, withClientModePlugin, 'nuxt-missing-route-metadata'), [
    ['pages/home.vue', 2],
  ]);

  const withServerModePlugin = {
    'nuxt.config.yaml': "plugins:\n  - src: '~/plugins/title'\n    mode: server\n",
    'plugins/title.ts': "useHead({ title: 'Server Title' });",
    'pages/home.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, withServerModePlugin, 'nuxt-missing-route-metadata'), []);
});

test('SvelteKit respects layout reset boundaries and re-exported ssr options', (context) => {
  const files = {
    'src/routes/app/+layout.ts': 'export const ssr = false;',
    'src/routes/app/sub/+layout@.svelte': sveltePage('', '<slot />'),
    'src/routes/app/sub/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet items = [];\nonMount(async () => {\n  items = await (await fetch('/api/items')).json();\n});",
      '<p>{items}</p>',
    ),
    'src/routes/reexport/+page.ts': 'const ssr = false; export { ssr };',
    'src/routes/reexport/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet items = [];\nonMount(async () => {\n  items = await (await fetch('/api/items')).json();\n});",
      '<p>{items}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-client-fetched-page-content'), [
    ['src/routes/app/sub/+page.svelte', 5],
  ]);
});

test('Nuxt TOML config resists prototype pollution and preserves multiline string state', (context) => {
  const files = {
    'nuxt.config.toml': [
      'srcDir = "src"',
      'runtimeConfig.public.banner = """',
      '[example]',
      '"""',
      'app.head.title = "Site"',
      '[__proto__]',
      'pollutedMarker = true',
    ].join('\n'),
    'pages/control.vue': vuePage('const heading = "Control";'),
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  try {
    assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), []);
    assert.equal(Object.getOwnPropertyDescriptor(Object.prototype, 'pollutedMarker'), undefined);
  } finally {
    Reflect.deleteProperty(Object.prototype, 'pollutedMarker');
  }

  const tomlArrayTablesAndNumbers = {
    'nuxt.config.toml': [
      'srcDir = "src"',
      'modules = ["@nuxtjs/seo", ["./modules/cache", { maxAge = 1_000 }]]',
      '[[plugins]]',
      'src = "~/plugins/client-only"',
      'mode = "client"',
    ].join('\n'),
    'pages/control.vue': vuePage('const heading = "Control";'),
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, tomlArrayTablesAndNumbers, 'nuxt-missing-route-metadata'), []);

  const tomlClientPluginOnly = {
    'nuxt.config.toml': [
      'srcDir = "src"',
      '[[plugins]]',
      'src = "~/plugins/title"',
      'mode = "client"',
      '[[plugins]]',
      'src = "~/plugins/other"',
      'mode = "server"',
    ].join('\n'),
    'src/plugins/title.ts': "useHead({ title: 'Client Only' });",
    'src/plugins/other.ts': 'export default defineNuxtPlugin(() => {});',
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, tomlClientPluginOnly, 'nuxt-missing-route-metadata'), [
    ['src/pages/index.vue', 2],
  ]);

  const tomlServerPluginOnly = {
    'nuxt.config.toml': ['srcDir = "src"', '[[plugins]]', 'src = "~/plugins/title"', 'mode = "server"'].join('\n'),
    'src/plugins/title.ts': "useHead({ title: 'Server Title' });",
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, tomlServerPluginOnly, 'nuxt-missing-route-metadata'), []);
});

test('Nuxt inspects explicitly registered server plugins outside dir.plugins', (context) => {
  const files = {
    'nuxt.config.ts': "export default defineNuxtConfig({ srcDir: 'src', plugins: ['~/boot/title.ts'] });",
    'src/boot/title.ts': "useHead({ title: 'Site' });",
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), []);

  const rootAliasPlugin = {
    'nuxt.config.ts': "export default defineNuxtConfig({ srcDir: 'src', plugins: ['~~/plugins/title'] });",
    'plugins/title.ts': "useHead({ title: 'Root Site' });",
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, rootAliasPlugin, 'nuxt-missing-route-metadata'), []);
});

test('SvelteKit allows dots in layout reset targets and starts page resets at the page directory', (context) => {
  const dottedLayoutReset = {
    'src/routes/releases.v1/+layout.ts': 'export const ssr = false;',
    'src/routes/releases.v1/section/+layout.ts': 'export const ssr = true;',
    'src/routes/releases.v1/section/detail/+layout@releases.v1.svelte': sveltePage('', '<slot />'),
    'src/routes/releases.v1/section/detail/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet items = [];\nonMount(async () => {\n  items = await (await fetch('/api/items')).json();\n});",
      '<p>{items}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, dottedLayoutReset, 'svelte-client-fetched-page-content'), []);

  const pageResetWithoutLayout = {
    'src/routes/catalog/+page@catalog.svelte': sveltePage('const heading = "Catalog";', '<h1>{heading}</h1>'),
  };
  assert.deepEqual(findings(context, kitPackage, pageResetWithoutLayout, 'svelte-missing-route-metadata'), [
    ['src/routes/catalog/+page@catalog.svelte', 2],
  ]);

  const pageResetToSelfDir = {
    'src/routes/catalog/+layout.svelte': sveltePage('', '<svelte:head><title>Catalog</title></svelte:head><slot />'),
    'src/routes/catalog/+page@catalog.svelte': sveltePage('const heading = "Catalog";', '<h1>{heading}</h1>'),
  };
  assert.deepEqual(findings(context, kitPackage, pageResetToSelfDir, 'svelte-missing-route-metadata'), []);

  const mutableSsrExport = {
    'src/routes/mutable/+page.ts': 'let ssr = false; ssr = true; export { ssr };',
    'src/routes/mutable/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet items = [];\nonMount(async () => {\n  items = await (await fetch('/api/items')).json();\n});",
      '<p>{items}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, mutableSsrExport, 'svelte-client-fetched-page-content'), []);
});

test('Nuxt tracks final CJS export, TOML inline tables/multiline arrays, and unknown dir.pages', (context) => {
  const reassignedCjs = {
    'nuxt.config.cjs': [
      "module.exports = { srcDir: 'src' };",
      "module.exports = { srcDir: 'src', app: { head: { title: 'Site' } } };",
    ].join('\n'),
    'pages/control.vue': vuePage('const heading = "Control";'),
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, reassignedCjs, 'nuxt-missing-route-metadata'), []);

  const detachedExportsDefault = {
    'nuxt.config.cjs': [
      "module.exports = { srcDir: 'src', app: { head: { title: 'Site' } } };",
      "exports.default = { srcDir: 'src' };",
    ].join('\n'),
    'pages/control.vue': vuePage('const heading = "Control";'),
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, detachedExportsDefault, 'nuxt-missing-route-metadata'), []);

  const mutatedCjsSsr = {
    'nuxt.config.cjs': ['module.exports = { ssr: false };', 'module.exports.ssr = true;'].join('\n'),
    'pages/index.vue': vuePage(
      "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, mutatedCjsSsr, 'nuxt-client-fetched-page-content'), [
    ['pages/index.vue', 2],
  ]);

  const overwrittenCjsSsr = {
    'nuxt.config.cjs': ['module.exports = { ssr: false };', 'module.exports = { ssr: true };'].join('\n'),
    'pages/index.vue': vuePage(
      "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, overwrittenCjsSsr, 'nuxt-client-fetched-page-content'), [
    ['pages/index.vue', 2],
  ]);

  const tomlInlineTable = {
    'nuxt.config.toml': ['srcDir = "src"', 'app.head = { title = "Site" }'].join('\n'),
    'pages/control.vue': vuePage('const heading = "Control";'),
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, tomlInlineTable, 'nuxt-missing-route-metadata'), []);

  const tomlMultilineModules = {
    'nuxt.config.toml': ['srcDir = "src"', 'modules = [', '  # SEO module', '  "@nuxtjs/seo",', ']'].join('\n'),
    'pages/control.vue': vuePage('const heading = "Control";'),
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, tomlMultilineModules, 'nuxt-missing-route-metadata'), []);

  const dynamicDirPages = {
    'nuxt.config.ts': [
      'const pagesDirectory = getPagesDir();',
      "export default defineNuxtConfig({ srcDir: 'src', dir: { pages: pagesDirectory } });",
    ].join('\n'),
    'src/pages/unused.vue': vuePage('const heading = "Unused";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, dynamicDirPages, 'nuxt-missing-route-metadata'), []);

  const shorthandAndProdOverride = {
    'nuxt.config.ts': [
      'const ssr = false;',
      'export default defineNuxtConfig({ ssr, $production: { ssr: true } });',
    ].join('\n'),
    'pages/index.vue': vuePage(
      "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, shorthandAndProdOverride, 'nuxt-client-fetched-page-content'), [
    ['pages/index.vue', 2],
  ]);

  const shorthandSsrDisabled = {
    'nuxt.config.ts': ['const ssr = false;', 'export default defineNuxtConfig({ ssr });'].join('\n'),
    'pages/index.vue': vuePage(
      "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, shorthandSsrDisabled, 'nuxt-client-fetched-page-content'), []);

  const nuxt4ShellWithSrcDir = {
    'nuxt.config.ts': "export default defineNuxtConfig({ srcDir: 'src' });",
    'src/app/app.vue': vuePage("useHead({ title: 'Nuxt 4 Shell' });", '<NuxtPage />'),
    'src/pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, nuxt4ShellWithSrcDir, 'nuxt-missing-route-metadata'), []);

  const dynamicDirPlugins = {
    'nuxt.config.ts': 'export default defineNuxtConfig({ dir: { plugins: getPluginsDir() } });',
    'plugins/stale.ts': "useHead({ title: 'Stale Default' });",
    'pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, dynamicDirPlugins, 'nuxt-missing-route-metadata'), []);
});

test('seo meta-framework rules handle secondary outlets, template bindings, reset layouts, and overrides', (context) => {
  // Angular secondary-outlet children do not trigger missing-title findings.
  const angularFiles = {
    'app.routes.ts': `import { Routes } from '@angular/router';
class Home {} class Panel {} class Help {}
export const routes: Routes = [
  { path: '', component: Home, title: 'Home' },
  { path: 'tools', outlet: 'sidebar', component: Panel, children: [{ path: 'help', component: Help }] },
];`,
  };
  assert.deepEqual(findings(context, angularPackage, angularFiles, 'angular-route-missing-title'), []);

  // SvelteKit blank <title> still reports; +layout@.svelte reset layout with title satisfies child; aliased re-export resolves target.
  const svelteFiles = {
    'src/routes/blank/+page.svelte': sveltePage(
      'export const x = 1;',
      '<svelte:head><title>   </title></svelte:head><p>{x}</p>',
    ),
    'src/routes/shop/+layout@.svelte': '<svelte:head><title>Shop</title></svelte:head><slot />',
    'src/routes/shop/+page.svelte': sveltePage('export const y = 1;', '<p>{y}</p>'),
    'src/routes/alias/helper.ts': `export async function fastLoad({ fetch }: any) {
  return Promise.all([fetch('/api/a'), fetch('/api/b')]);
}
async function load({ fetch }: any) {
  const a = await fetch('/api/a');
  const b = await fetch('/api/b');
  return { a, b };
}
export { fastLoad as load };`,
    'src/routes/alias/+page.ts': `export { load } from './helper';`,
  };
  assert.deepEqual(findings(context, kitPackage, svelteFiles, 'svelte-missing-route-metadata'), [
    ['src/routes/blank/+page.svelte', 2],
  ]);
  assert.deepEqual(findings(context, kitPackage, svelteFiles, 'svelte-load-fetch-waterfall'), []);

  // Nuxt: kebab-case <seo-head>, v-for shadowing, client-only onMounted useHead, $production ssr: false.
  const nuxtFiles = {
    'nuxt.config.ts': `export default defineNuxtConfig({ $production: { ssr: false } });`,
    'pages/kebab.vue': vuePage('const x = 1;', '<seo-head /><p>{{ x }}</p>'),
    'pages/vfor.vue': vuePage(
      "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p v-for="items in [\'Static\']">{{ items }}</p>',
    ),
    'pages/client-head.vue': vuePage("onMounted(() => { useHead({ title: 'Late' }); });"),
  };
  assert.deepEqual(findings(context, nuxtPackage, nuxtFiles, 'nuxt-missing-route-metadata'), [
    ['pages/client-head.vue', 2],
    ['pages/vfor.vue', 2],
  ]);
  assert.deepEqual(findings(context, nuxtPackage, nuxtFiles, 'nuxt-client-fetched-page-content'), []);
  assert.deepEqual(
    findings(
      context,
      nuxtPackage,
      {
        'nuxt.config.ts': `export default defineNuxtConfig({ ssr: false });`,
        'pages/spa.vue': vuePage("const a = await useFetch('/api/a');\nconst b = await useFetch('/api/b');"),
      },
      'nuxt-fetch-waterfall',
    ),
    [],
  );

  // SvelteKit: keyed #each preserves outer `data` reads for server-data exception; +layout@.svelte retains root layout.
  const svelteKeyedAndRootReset = {
    'src/routes/+layout.svelte': '<svelte:head><title>Site</title></svelte:head><slot />',
    'src/routes/shop/+layout.svelte': '<slot />',
    'src/routes/shop/nested/+layout@.svelte': '<slot />',
    'src/routes/shop/nested/+page.ts': 'export function load() { return { id: 1, title: "Shop" }; }',
    'src/routes/shop/nested/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data: { id: number; title: string };\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });",
      '{#each [1] as item (data.id + item)}<h1>{data.title}</h1>{/each}<p>{items.length}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, svelteKeyedAndRootReset, 'svelte-missing-route-metadata'), []);
  assert.deepEqual(findings(context, kitPackage, svelteKeyedAndRootReset, 'svelte-client-fetched-page-content'), []);

  // SvelteKit: destructuring `{ data: label }` binds `label` (not `data`), while `{ data }` genuinely shadows `data`.
  const svelteDestructuredEach = {
    'src/routes/+layout.svelte': '<svelte:head><title>Site</title></svelte:head><slot />',
    'src/routes/alias/+page.ts': 'export function load() { return { title: "Alias" }; }',
    'src/routes/alias/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data: { title: string };\nconst rows = [{ data: 'row' }];\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });",
      '{#each rows as { data: label }}<h1>{data.title}</h1><span>{label}</span>{/each}<p>{items.length}</p>',
    ),
    'src/routes/shadowed/+page.ts': 'export function load() { return { title: "Shadowed" }; }',
    'src/routes/shadowed/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nexport let data: { title: string };\nconst rows = [{ data: { title: 'row' } }];\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });",
      '{#each rows as { data }}<h1>{data.title}</h1>{/each}<p>{items.length}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, svelteDestructuredEach, 'svelte-client-fetched-page-content'), [
    ['src/routes/shadowed/+page.svelte', 6],
  ]);

  // SvelteKit & Nuxt: destructuring property keys (`{ items: label }`) are not reads of `items`,
  // while computed keys, initializers, loop keys, and unshadowed body reads remain detected.
  const sveltePropKeyCases = {
    'src/routes/+layout.svelte': '<svelte:head><title>Site</title></svelte:head><slot />',
    'src/routes/prop-key/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nconst rows = [{ items: 'Static' }];\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });",
      '{#each rows as { items: label }}<p>{label}</p>{/each}',
    ),
    'src/routes/computed-key/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nconst rows = [{ a: 'Static' }];\nlet items = 'a';\nonMount(async () => { items = await (await fetch('/api/items')).text(); });",
      '{#each rows as { [items]: label }}<p>{label}</p>{/each}',
    ),
    'src/routes/initializer/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nconst rows = [{}];\nlet items = 'fallback';\nonMount(async () => { items = await (await fetch('/api/items')).text(); });",
      '{#each rows as { label = items }}<p>{label}</p>{/each}',
    ),
    'src/routes/keyed/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nconst rows = [{ items: 'Static' }];\nlet items = 'k';\nonMount(async () => { items = await (await fetch('/api/items')).text(); });",
      '{#each rows as { items: label } (items)}<p>{label}</p>{/each}',
    ),
    'src/routes/unshadowed-body/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nconst rows = [{ items: 'Static' }];\nlet items = '';\nonMount(async () => { items = await (await fetch('/api/items')).text(); });",
      '{#each rows as { items: label }}<p>{items}</p>{/each}',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, sveltePropKeyCases, 'svelte-client-fetched-page-content'), [
    ['src/routes/computed-key/+page.svelte', 5],
    ['src/routes/initializer/+page.svelte', 5],
    ['src/routes/keyed/+page.svelte', 5],
    ['src/routes/unshadowed-body/+page.svelte', 5],
  ]);

  const nuxtPropKeyCases = {
    'pages/prop-key.vue': vuePage(
      "const rows = [{ items: 'Static' }];\nconst items = ref([]);\nonMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<seo-head /><li v-for="{ items: label } in rows">{{ label }}</li>',
    ),
    'pages/computed-key.vue': vuePage(
      "const rows = [{ a: 'Static' }];\nconst items = ref('a');\nonMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<seo-head /><li v-for="{ [items]: label } in rows">{{ label }}</li>',
    ),
    'pages/initializer.vue': vuePage(
      "const rows = [{}];\nconst items = ref('fallback');\nonMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<seo-head /><li v-for="{ label = items } in rows">{{ label }}</li>',
    ),
    'pages/unshadowed-body.vue': vuePage(
      "const rows = [{ items: 'Static' }];\nconst items = ref('');\nonMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<seo-head /><li v-for="{ items: label } in rows">{{ items }}</li>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, nuxtPropKeyCases, 'nuxt-client-fetched-page-content'), [
    ['pages/computed-key.vue', 4],
    ['pages/initializer.vue', 4],
    ['pages/unshadowed-body.vue', 4],
  ]);
});

test('framework SEO rules resolve mutable configuration and shadowed bindings before reporting', (context) => {
  const refFilledInOnMounted = vuePage(
    "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
    '<p>{{ items }}</p>',
  );
  const svelteRefFilledInOnMount = sveltePage(
    "import { onMount } from 'svelte';\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });",
    '<p>{items.length}</p>',
  );

  // A const object's initializer is not its final value once a member is written, so `dir.pages` is unknown.
  const mutatedConstDir = {
    'nuxt.config.ts': [
      "const dir = { pages: 'pages' };",
      "dir.pages = 'views';",
      'export default defineNuxtConfig({ dir });',
    ].join('\n'),
    'pages/unused.vue': vuePage('const heading = "Unused";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, mutatedConstDir, 'nuxt-missing-route-metadata'), []);

  // An unchanged const object still resolves to its literal directory.
  const unchangedConstDir = {
    'nuxt.config.ts': ["const dir = { pages: 'views' };", 'export default defineNuxtConfig({ dir });'].join('\n'),
    'pages/stale.vue': vuePage('const heading = "Stale";'),
    'views/used.vue': vuePage('const heading = "Used";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, unchangedConstDir, 'nuxt-missing-route-metadata'), [
    ['views/used.vue', 2],
  ]);

  // A mutated `app` object hides an unchanged site-wide title, so the page must not be reported.
  const mutatedCjsApp = {
    'nuxt.config.cjs': [
      "module.exports = { app: { head: { title: 'Site' } } };",
      "module.exports.app.baseURL = '/docs/';",
    ].join('\n'),
    'pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, mutatedCjsApp, 'nuxt-missing-route-metadata'), []);

  // A configuration that is known to set no title still reports.
  const knownTitlelessApp = {
    'nuxt.config.ts':
      "export default defineNuxtConfig({ app: { head: { meta: [{ name: 'description', content: 'x' }] } } });",
    'pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, knownTitlelessApp, 'nuxt-missing-route-metadata'), [
    ['pages/index.vue', 2],
  ]);

  // Nitro applies the most specific matching route rule last, so `/catalog/**` turns SSR off under `/**`.
  const specificRouteRule = {
    'nuxt.config.ts': [
      'export default defineNuxtConfig({',
      "  routeRules: { '/**': { ssr: true }, '/catalog/**': { ssr: false } },",
      '});',
    ].join('\n'),
    'pages/catalog/item.vue': refFilledInOnMounted,
    'pages/other.vue': refFilledInOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, specificRouteRule, 'nuxt-client-fetched-page-content'), [
    ['pages/other.vue', 2],
  ]);

  // A final literal SSR write resolves, whether it enables or disables SSR.
  const finalFalseCjsSsr = {
    'nuxt.config.cjs': ['module.exports = { ssr: false };', 'module.exports.ssr = false;'].join('\n'),
    'pages/index.vue': refFilledInOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, finalFalseCjsSsr, 'nuxt-client-fetched-page-content'), []);

  // An SSR setting that cannot be resolved is not treated as enabled.
  const opaqueCjsSsr = {
    'nuxt.config.cjs': [
      'declare const spa: boolean;',
      'module.exports = { ssr: false };',
      'module.exports.ssr = spa;',
    ].join('\n'),
    'pages/index.vue': refFilledInOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, opaqueCjsSsr, 'nuxt-client-fetched-page-content'), []);

  // A write to a parameter that shadows the exported `ssr` binding says nothing about the export.
  const parameterWrite = {
    'src/routes/param/+page.ts': [
      'export const ssr = false;',
      'function normalize(ssr: boolean) {',
      '  ssr = true;',
      '  return ssr;',
      '}',
    ].join('\n'),
    'src/routes/param/+page.svelte': svelteRefFilledInOnMount,
  };
  assert.deepEqual(findings(context, kitPackage, parameterWrite, 'svelte-client-fetched-page-content'), []);

  // A write to the exported binding itself makes its runtime SSR setting dynamic/unknown, so the finding is suppressed.
  const exportedWrite = {
    'src/routes/toggle/+page.ts': ['let ssr = false;', 'ssr = true;', 'export { ssr };'].join('\n'),
    'src/routes/toggle/+page.svelte': svelteRefFilledInOnMount,
  };
  assert.deepEqual(findings(context, kitPackage, exportedWrite, 'svelte-client-fetched-page-content'), []);
});

test('Nuxt and SvelteKit review regressions: route rules, CJS/TOML/env config, uncalled hooks, and destructured SSR', (context) => {
  const vueOnMounted = vuePage(
    "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
    '<p>{{ items }}</p>',
  );

  // `/*` matches only single-segment routes, not nested `/catalog/item`.
  const singleSegmentWildcard = {
    'nuxt.config.ts':
      "export default defineNuxtConfig({ routeRules: { '/**': { ssr: false }, '/*': { ssr: true } } });",
    'pages/catalog/index.vue': vueOnMounted,
    'pages/catalog/item.vue': vueOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, singleSegmentWildcard, 'nuxt-client-fetched-page-content'), [
    ['pages/catalog/index.vue', 2],
  ]);

  // Merging environment and base `routeRules` lets base exact rules beat env catch-alls, and later duplicate keys win.
  const mergedAndDuplicateRules = {
    'nuxt.config.ts': [
      'export default defineNuxtConfig({',
      "  routeRules: { '/catalog/item': { ssr: false }, '/blog': { ssr: true }, '/blog': { ssr: false } },",
      "  $production: { routeRules: { '/**': { ssr: true } } },",
      '});',
    ].join('\n'),
    'pages/catalog/item.vue': vueOnMounted,
    'pages/blog.vue': vueOnMounted,
    'pages/about.vue': vueOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, mergedAndDuplicateRules, 'nuxt-client-fetched-page-content'), [
    ['pages/about.vue', 2],
  ]);

  // Dynamic `ssr` expressions, uncalled `onMounted` functions, and placeholder-only `titleTemplate` values.
  const dynamicSsrAndUncalled = {
    'nuxt.config.ts': "export default defineNuxtConfig({ ssr: process.env.SPA !== '1' });",
    'pages/index.vue': vueOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, dynamicSsrAndUncalled, 'nuxt-client-fetched-page-content'), []);

  const uncalledOnMounted = {
    'pages/index.vue': vuePage(
      "const items = ref([]); function unused() { onMounted(async () => { items.value = await $fetch('/api/items'); }); }",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, uncalledOnMounted, 'nuxt-client-fetched-page-content'), []);

  const placeholderTemplate = {
    'app.vue': vuePage("useHead({ titleTemplate: '%s' });", '<NuxtPage />'),
    'pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, placeholderTemplate, 'nuxt-missing-route-metadata'), [
    ['pages/index.vue', 2],
  ]);

  // CJS: Object.assign, bracket replacement, computed key invalidation, and non-identity call rejection.
  const cjsMutations = {
    'nuxt.config.cjs': ['module.exports = { ssr: true };', "const key = 'ssr';", 'module.exports[key] = false;'].join(
      '\n',
    ),
    'pages/index.vue': vueOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, cjsMutations, 'nuxt-client-fetched-page-content'), []);

  const cjsBracketReplace = {
    'nuxt.config.cjs': ['module.exports = { ssr: true };', "module['exports'] = { ssr: false };"].join('\n'),
    'pages/index.vue': vueOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, cjsBracketReplace, 'nuxt-client-fetched-page-content'), []);

  const cjsObjectAssignCall = {
    'nuxt.config.cjs': 'module.exports = Object.assign({ ssr: true }, { ssr: false });',
    'pages/index.vue': vueOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, cjsObjectAssignCall, 'nuxt-client-fetched-page-content'), []);

  // TOML basic string escape decoding (`\u002F`) and `$production` title/dir overrides.
  const tomlEscapedModule = {
    'nuxt.config.toml': 'modules = ["@nuxtjs\\u002Fseo"]',
    'pages/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, tomlEscapedModule, 'nuxt-missing-route-metadata'), []);

  const productionOverrides = {
    'nuxt.config.ts': [
      'export default defineNuxtConfig({',
      "  dir: { pages: 'pages' },",
      "  $production: { dir: { pages: 'views' }, app: { head: { title: 'Prod' } } },",
      '});',
    ].join('\n'),
    'pages/unused.vue': vuePage('const heading = "Unused";'),
    'views/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, productionOverrides, 'nuxt-missing-route-metadata'), []);

  // Shadowed config object write does not invalidate top-level `const dirs`, and SvelteKit destructured `ssr` is dynamic.
  const shadowedConfigWrite = {
    'nuxt.config.ts': [
      "const dirs = { pages: 'views' };",
      'function helper(dirs: { pages: string }) { dirs.pages = "other"; }',
      'export default defineNuxtConfig({ dir: dirs });',
    ].join('\n'),
    'views/index.vue': vuePage('const heading = "Home";'),
  };
  assert.deepEqual(findings(context, nuxtPackage, shadowedConfigWrite, 'nuxt-missing-route-metadata'), [
    ['views/index.vue', 2],
  ]);

  const destructuredSsr = {
    'src/routes/destructured/+page.ts': 'let ssr = true; ({ ssr } = { ssr: false }); export { ssr };',
    'src/routes/destructured/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet items = [];\nonMount(async () => {\n  items = await (await fetch('/api/items')).json();\n});",
      '<p>{items}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, destructuredSsr, 'svelte-client-fetched-page-content'), []);
});

test('nuxt nested-page markup is stripped without leaving a rebuilt script tag', (context) => {
  for (const markup of ['<scr<script>ipt>', '<<!-- -->script>', '<NuxtPage /><scr<script>ipt>']) {
    const sanitized = stripHtmlTags(markup);
    assert.doesNotMatch(sanitized, /<\s*\/?\s*script/i);
    assert.doesNotMatch(sanitized, /<[^>]*>/);
  }
  assert.equal(stripHtmlTags('<h1>Shop</h1>'), 'Shop');
  const files = {
    'pages/nested-script.vue': vuePage(
      'definePageMeta({ layout: false });\nconst z = 1;',
      '<scr<script>ipt><NuxtPage />',
    ),
    'pages/nested-host.vue': vuePage('definePageMeta({ layout: false });\nconst y = 1;', '<main><NuxtPage /></main>'),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [
    ['pages/nested-script.vue', 2],
  ]);
});

test('Nuxt route-level SSR applies only to the statically matched leaf page', (context) => {
  const content =
    "const products = ref([]); onMounted(async () => { products.value = await $fetch('/api/products'); });";
  const files = {
    'nuxt.config.ts': `export default defineNuxtConfig({
      experimental: { inlineRouteRules: true },
      routeRules: {
        '/preview': { ssr: false },
        '/docs': { ssr: false },
        '/shared': { ssr: false },
        '/renamed': { ssr: false },
        '/docs-api.v2': { ssr: false },
        '/grouped': { ssr: false },
        '/leaf': { ssr: false },
        '/café': { ssr: false },
      },
    });`,
    'pages/preview.vue': vuePage(content, '<p>{{ products }}</p>'),
    'pages/products.vue': vuePage(content, '<p>{{ products }}</p>'),
    'pages/docs/index.vue': vuePage(content, '<p>{{ products }}</p>'),
    'pages/shared.vue': vuePage(content, '<p>{{ products }}</p><NuxtPage />'),
    'pages/shared/child.vue': vuePage('const heading = "Shared";', '<p>{{ heading }}</p>'),
    'pages/renamed.vue': vuePage("definePageMeta({ path: '/other' }); " + content, '<p>{{ products }}</p>'),
    'pages/docs-api.v2.vue': vuePage(content, '<p>{{ products }}</p>'),
    'pages/(marketing)/grouped.vue': vuePage(content, '<p>{{ products }}</p>'),
    'pages/docs/child.vue': vuePage('const heading = "Child";', '<p>{{ heading }}</p>'),
    'pages/leaf.vue': vuePage(content, '<p>{{ products }}</p>'),
    'pages/leaf/readme.md': 'Asset notes',
    'pages/leaf/helper.ts': 'export const helper = true;',
    'pages/leaf/assets/logo.png': 'png',
    'pages/café.vue': vuePage(content, '<p>{{ products }}</p>'),
    'pages/inline-spa.vue': vuePage('defineRouteRules({ ssr: false }); ' + content, '<p>{{ products }}</p>'),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/products.vue', 2],
    ['pages/renamed.vue', 2],
    ['pages/shared.vue', 2],
  ]);
  const inactive = {
    ...files,
    'nuxt.config.js': 'export default defineNuxtConfig({});',
    'nuxt.config.ts': files['nuxt.config.ts'],
  };
  assert.ok(
    findings(context, nuxtPackage, inactive, 'nuxt-client-fetched-page-content').some(
      ([file]) => file === 'pages/preview.vue',
    ),
  );
  for (const override of [
    "$production: { routeRules: { '/preview': { ssr: true } } }",
    "$development: { routeRules: { '/preview': { ssr: true } } }",
    "$staging: { routeRules: { '/preview': { ssr: true } } }",
    "modules: ['./modules/custom-routes']",
  ]) {
    const overridden = {
      ...files,
      'nuxt.config.ts': `export default defineNuxtConfig({
        routeRules: { '/preview': { ssr: false } },
        ${override},
      });`,
    };
    assert.ok(
      findings(context, nuxtPackage, overridden, 'nuxt-client-fetched-page-content').some(
        ([file]) => file === 'pages/preview.vue',
      ),
      override,
    );
  }
  const computedRule = {
    ...files,
    'nuxt.config.ts': `export default defineNuxtConfig({
      routeRules: { '/preview': { ssr: false }, [dynamicRule]: { ssr: true } },
    });`,
  };
  assert.ok(
    findings(context, nuxtPackage, computedRule, 'nuxt-client-fetched-page-content').some(
      ([file]) => file === 'pages/preview.vue',
    ),
    'computed routeRules key',
  );
});

test('Nuxt inline route rules require an effective experimental opt-in', (context) => {
  const files = {
    'pages/preview.vue': vuePage(
      "defineRouteRules({ ssr: false }); const products = ref([]); onMounted(async () => { products.value = await $fetch('/api/products'); });",
      '<p>{{ products }}</p>',
    ),
  };
  const rule = 'nuxt-client-fetched-page-content';
  const reported = [['pages/preview.vue', 2]];
  assert.deepEqual(findings(context, nuxtPackage, files, rule), reported);

  for (const [options, expected] of [
    ['', reported],
    ['experimental: { inlineRouteRules: false }', reported],
    ['experimental: { inlineRouteRules: isEnabled() }', reported],
    ['experimental: { inlineRouteRules: true }', []],
    ['experimental: { inlineRouteRules: false }, $production: { experimental: { inlineRouteRules: true } }', []],
    [
      'experimental: { inlineRouteRules: true }, $env: { production: { experimental: { inlineRouteRules: false } } }',
      reported,
    ],
    ["experimental: { inlineRouteRules: true }, routeRules: { '/preview': { ssr: true } }", reported],
    ["experimental: { inlineRouteRules: false }, routeRules: { '/preview': { ssr: false } }", []],
    ['ssr: false', []],
  ] as const) {
    const config = { ...files, 'nuxt.config.ts': `export default defineNuxtConfig({ ${options} });` };
    assert.deepEqual(findings(context, nuxtPackage, config, rule), expected, options);
  }
});

test('Nuxt prefixed wildcards match one segment and defer to exact routes', (context) => {
  const waterfall = vuePage("const a = await useFetch('/api/a');\nconst b = await useFetch('/api/b');");
  const files = {
    'nuxt.config.ts': `export default defineNuxtConfig({
      routeRules: { '/admin/*': { ssr: false }, '/admin/x': { ssr: true }, '/admin/**': { ssr: true } },
    });`,
    'pages/admin/users.vue': waterfall,
    'pages/admin/x.vue': waterfall,
    'pages/admin/nested/list.vue': waterfall,
    'pages/admin/[...slug].vue': waterfall,
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-fetch-waterfall'), [
    ['pages/admin/[...slug].vue', 3],
    ['pages/admin/nested/list.vue', 3],
    ['pages/admin/x.vue', 3],
  ]);
});

test('Nuxt route rules match dynamic pages, route groups and catch-all routes the same way in both rules', (context) => {
  const filledOnMounted = vuePage(
    "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
    '<p>{{ items }}</p>',
  );
  const clientOnlySubtree = {
    'nuxt.config.ts': "export default defineNuxtConfig({ routeRules: { '/products/**': { ssr: false } } });",
    'pages/products/[id].vue': filledOnMounted,
    'pages/products/list.vue': filledOnMounted,
    'pages/about.vue': filledOnMounted,
  };
  assert.deepEqual(findings(context, nuxtPackage, clientOnlySubtree, 'nuxt-client-fetched-page-content'), [
    ['pages/about.vue', 2],
  ]);

  // A route group adds no URL segment, and `/*` covers one segment, not every path a catch-all page serves.
  const waterfall = vuePage("const a = await useFetch('/api/a');\nconst b = await useFetch('/api/b');");
  const groupedAndCatchAll = {
    'nuxt.config.ts':
      "export default defineNuxtConfig({ routeRules: { '/deals': { ssr: false }, '/*': { ssr: false } } });",
    'pages/(shop)/deals.vue': waterfall,
    'pages/[...slug].vue': waterfall,
  };
  assert.deepEqual(findings(context, nuxtPackage, groupedAndCatchAll, 'nuxt-fetch-waterfall'), [
    ['pages/[...slug].vue', 3],
  ]);
});

// How often a scan touches each matching path, counted through spies on the file system calls the rules make.
function fileSystemTouches(
  context: TestContext,
  files: Record<string, string>,
  packageJson: string,
  matches: (normalizedPath: string) => boolean,
): number {
  const root = tempProject(context, { 'tsconfig.json': config, 'package.json': packageJson, ...files });
  const opened = context.mock.method(fs, 'openSync');
  const probed = context.mock.method(fs, 'existsSync');
  const listed = context.mock.method(fs, 'readdirSync');
  try {
    const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
    assert.ok('findings' in output);
  } finally {
    for (const spy of [opened, probed, listed]) spy.mock.restore();
  }
  const touchedPaths = [
    ...opened.mock.calls.map((call) => call.arguments[0]),
    ...probed.mock.calls.map((call) => call.arguments[0]),
    ...listed.mock.calls.map((call) => call.arguments[0]),
  ];
  return touchedPaths.filter((touched) => matches(String(touched).replaceAll('\\', '/'))).length;
}

function numberedPages(count: number, fileName: (index: number) => string, page: string): Record<string, string> {
  return Object.fromEntries(Array.from({ length: count }, (_, index) => [fileName(index), page]));
}

test('Nuxt page checks read the project config, plugins and shells once per scan', (context) => {
  const page = vuePage(
    "const items = ref([]); onMounted(async () => { items.value = await $fetch('/api/items'); });",
    '<p>{{ items }}</p>',
  );
  const project = (count: number) => ({
    'nuxt.config.ts': 'export default defineNuxtConfig({ app: { head: { meta: [] } } });',
    'plugins/analytics.ts': 'export default 1;',
    'layouts/default.vue': vuePage("const shell = 'shell';", '<slot />'),
    ...numberedPages(count, (index) => `pages/page${index}.vue`, page),
  });
  const shared = (file: string) => /\/(?:nuxt\.config\.|plugins$|app\.vue$|layouts\/default\.vue$)/.test(file);
  const few = fileSystemTouches(context, project(2), nuxtPackage, shared);
  assert.ok(few > 0);
  assert.equal(fileSystemTouches(context, project(6), nuxtPackage, shared), few);
});

test('SvelteKit page checks read each shared layout directory once per scan', (context) => {
  const page = sveltePage(
    "import { onMount } from 'svelte';\nlet items = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });",
    '<p>{items}</p>',
  );
  const project = (count: number) => ({
    'src/routes/+layout.svelte': '<slot />',
    'src/routes/+layout.ts': 'export const prerender = false;',
    ...numberedPages(count, (index) => `src/routes/page${index}/+page.svelte`, page),
  });
  const rootLayout = (file: string) => /\/src\/routes(?:\/\+layout[^/]*)?$/.test(file);
  const few = fileSystemTouches(context, project(2), kitPackage, rootLayout);
  assert.ok(few > 0);
  assert.equal(fileSystemTouches(context, project(6), kitPackage, rootLayout), few);
});
