// The Next.js SEO and data rules' equivalents for Nuxt, SvelteKit and Angular.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test, { type TestContext } from 'node:test';
import { manifestDependencies, withSeoPackageInventory } from '../../lib/performance/frontend/seo/package-inventory.js';
import { tempProject } from '../shared/temp-project.js';
import { standaloneExamples } from '../../lib/editor/standalone-performance-examples.js';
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
const plainVuePage = (script: string, template = '<h1>Page</h1>') =>
  `<script lang="ts">\n${script}\n</script>\n\n<template>\n  ${template}\n</template>\n`;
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
    'nuxt.config.ts':
      "export default defineNuxtConfig({ app: { head: { title: 'Shop', titleTemplate: '%s | Shop' } } });\n",
  };
  assert.deepEqual(findings(context, nuxtPackage, configTitle, 'nuxt-missing-route-metadata'), []);
  const templateOnly = {
    ...page,
    'nuxt.config.ts': "export default defineNuxtConfig({ app: { head: { titleTemplate: '%s %separator' } } });\n",
  };
  assert.deepEqual(findings(context, nuxtPackage, templateOnly, 'nuxt-missing-route-metadata'), [
    ['pages/index.vue', 2],
  ]);
  const templateFallback = {
    ...page,
    'nuxt.config.ts': "export default defineNuxtConfig({ app: { head: { titleTemplate: '%s %separator Shop' } } });\n",
  };
  assert.deepEqual(findings(context, nuxtPackage, templateFallback, 'nuxt-missing-route-metadata'), []);
  const appTitle = { ...page, 'app.vue': vuePage("useHead({ titleTemplate: 'Shop' });", '<NuxtPage />') };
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

test('nuxt route rules follow production overrides and the most specific pattern', (context) => {
  const page =
    '<script setup lang="ts">\nconst items = ref([]);\nonMounted(async () => { items.value = await $fetch(\'/api/items\'); });\n</script>\n\n<template>\n  <p>{{ items }}</p>\n</template>\n';
  const files = {
    'nuxt.config.ts': `export default defineNuxtConfig({
  routeRules: { '/**': { ssr: false } },
  $production: { routeRules: { '/catalog/**': { ssr: true }, '/blog/**': { ssr: true } } },
});`,
    'pages/catalog/users.vue': page,
    'pages/blog/index.vue': page,
    'pages/about.vue': page,
  };
  // A production override re-enables SSR for the patterns it names; `/**` still disables the rest.
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/blog/index.vue', 3],
    ['pages/catalog/users.vue', 3],
  ]);
});

test('nuxt metadata resolves head options and shorthand titles', (context) => {
  const files = {
    'pages/description-only.vue': vuePage(
      "const metadata = { description: 'Only a description' };\nuseHead(metadata);",
      '<p>Static</p>',
    ),
    'pages/titled.vue': vuePage("const metadata = { title: 'Titled' };\nuseHead(metadata);", '<p>Static</p>'),
    'pages/shorthand-empty.vue': vuePage('const title = undefined;\nuseHead({ title });', '<p>Static</p>'),
    'pages/shorthand-titled.vue': vuePage("const title = 'Shorthand';\nuseHead({ title });", '<p>Static</p>'),
    'pages/unknown.vue': vuePage('useHead(headFor(route));', '<p>Static</p>'),
  };
  // Options that can supply no title are no evidence of one, while options of unknown shape still are.
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [
    ['pages/description-only.vue', 2],
    ['pages/shorthand-empty.vue', 2],
  ]);
});

test('nuxt metadata reads a head call inside a plugin callback', (context) => {
  const page = { 'pages/index.vue': vuePage("const greeting = 'Hello';", '<p>{{ greeting }}</p>') };
  const titled = {
    ...page,
    'plugins/title.ts': "export default defineNuxtPlugin(() => {\n  useHead({ titleTemplate: '%s | Shop' });\n});\n",
  };
  assert.deepEqual(findings(context, nuxtPackage, titled, 'nuxt-missing-route-metadata'), []);
  const descriptionOnly = {
    ...page,
    'plugins/description.ts': "export default defineNuxtPlugin(() => {\n  useHead({ description: 'Shop' });\n});\n",
  };
  assert.deepEqual(findings(context, nuxtPackage, descriptionOnly, 'nuxt-missing-route-metadata'), [
    ['pages/index.vue', 2],
  ]);
});

test('a script that only holds a comment still reports missing metadata', (context) => {
  const nuxtFiles = {
    'pages/commented.vue':
      '<script setup lang="ts">\n// Static page\n</script>\n\n<template>\n  <p>Static</p>\n</template>\n',
  };
  assert.deepEqual(findings(context, nuxtPackage, nuxtFiles, 'nuxt-missing-route-metadata'), [
    ['pages/commented.vue', 9],
  ]);
  const svelteFiles = {
    'src/routes/commented/+page.svelte': '<script lang="ts">\n// Static page\n</script>\n\n<h1>Static</h1>\n',
  };
  assert.deepEqual(findings(context, kitPackage, svelteFiles, 'svelte-missing-route-metadata'), [
    ['src/routes/commented/+page.svelte', 7],
  ]);
});

test('client fetch follows named mount callbacks and the helpers they call', (context) => {
  const nuxtFiles = {
    'pages/named.vue': vuePage(
      "const items = ref([]);\nonMounted(fetchItems);\nasync function fetchItems() {\n  items.value = await $fetch('/api/items');\n}",
      '<p>{{ items }}</p>',
    ),
    'pages/helper.vue': vuePage(
      "const items = ref([]);\nonMounted(() => {\n  load();\n});\nasync function load() {\n  items.value = await $fetch('/api/items');\n}",
      '<p>{{ items }}</p>',
    ),
    // Setup code also runs on the server, so only a hook makes a helper's fetch client-only.
    'pages/setup-helper.vue': vuePage(
      "const items = ref([]);\nloadItems();\nasync function loadItems() {\n  items.value = await $fetch('/api/items');\n}",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, nuxtFiles, 'nuxt-client-fetched-page-content'), [
    ['pages/helper.vue', 7],
    ['pages/named.vue', 5],
  ]);
  const svelteFiles = {
    'src/routes/named/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet posts = [];\nonMount(loadPosts);\nasync function loadPosts() {\n  posts = await (await fetch('/api/posts')).json();\n}",
      '<p>{posts}</p>',
    ),
    'src/routes/helper/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet posts = [];\nonMount(() => {\n  load();\n});\nasync function load() {\n  posts = await (await fetch('/api/posts')).json();\n}",
      '<p>{posts}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, svelteFiles, 'svelte-client-fetched-page-content'), [
    ['src/routes/helper/+page.svelte', 8],
    ['src/routes/named/+page.svelte', 6],
  ]);
});

test('markup expressions ignore object property keys but keep real reads', (context) => {
  const script = "const items = ref([]);\nonMounted(async () => { items.value = await $fetch('/api/items'); });";
  const files = {
    'pages/class-key.vue': vuePage(script, '<div :class="{ items: true }">Static</div>'),
    'pages/class-value.vue': vuePage(script, '<div :class="{ active: items.length }">Content</div>'),
    'pages/shorthand.vue': vuePage(script, '<div :class="{ items }">Content</div>'),
    'pages/computed.vue': vuePage(script, '<div :class="{ [items]: true }">Content</div>'),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/class-value.vue', 3],
    ['pages/computed.vue', 3],
    ['pages/shorthand.vue', 3],
  ]);
});

test('a sign applied to response data still fills rendered content', (context) => {
  const nuxtFiles = {
    'pages/views.vue': vuePage(
      "const views = ref(0);\nonMounted(async () => {\n  views.value = +(await $fetch('/api/views')).count;\n});",
      '<p>{{ views }}</p>',
    ),
    'pages/literal.vue': vuePage(
      "const step = ref(0);\nonMounted(async () => {\n  await $fetch('/api/ping');\n  step.value = -1;\n});",
      '<p>{{ step }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, nuxtFiles, 'nuxt-client-fetched-page-content'), [
    ['pages/views.vue', 4],
  ]);
  const svelteFiles = {
    'src/routes/total/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet total = 0;\nonMount(async () => {\n  total = +(await (await fetch('/api/total')).json()).count;\n});",
      '<p>{total}</p>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, svelteFiles, 'svelte-client-fetched-page-content'), [
    ['src/routes/total/+page.svelte', 5],
  ]);
});

test('nuxt-fetch-waterfall keeps reporting independent requests beside an unrelated local', (context) => {
  const files = {
    'pages/locale.vue': vuePage(
      "const { data: posts } = await useFetch('/api/posts');\nconst locale = 'en';\nconst { data: tags } = await useFetch(() => `/api/tags?locale=${locale}`);",
    ),
    'pages/literal-local.vue': vuePage(
      "const { data: posts } = await useFetch('/api/posts');\nconst page = 1;\nconst { data: tags } = await useFetch('/api/tags', { query: { page } });",
    ),
    // A local declared from the first response still makes the second request depend on it.
    'pages/derived.vue': vuePage(
      "const { data: posts } = await useFetch('/api/posts');\nconst slug = posts.value.slug;\nconst { data: tags } = await useFetch(() => `/api/tags/${slug}`);",
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-fetch-waterfall'), [
    ['pages/literal-local.vue', 4],
    ['pages/locale.vue', 4],
  ]);
});

test('svelte client-fetch recognizes load data bound under another name', (context) => {
  const files = {
    'src/routes/+layout.svelte': '<svelte:head><title>Site</title></svelte:head><slot />',
    'src/routes/aliased/+page.ts': "export function load() { return { title: 'Aliased' }; }",
    'src/routes/aliased/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet { data: pageData } = $props();\nlet comments = [];\nonMount(async () => { comments = await (await fetch('/api/comments')).json(); });",
      '<h1>{pageData.title}</h1><aside>{comments.length} comments</aside>',
    ),
    'src/routes/shorthand/+page.ts': "export function load() { return { title: 'Shorthand' }; }",
    'src/routes/shorthand/+page.svelte': sveltePage(
      "import { onMount } from 'svelte';\nlet { data } = $props();\nlet comments = [];\nonMount(async () => { comments = await (await fetch('/api/comments')).json(); });",
      '<h1>{data.title}</h1><aside>{comments.length} comments</aside>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-client-fetched-page-content'), []);
});

test('client fetch reads request methods and the values a chain or operator stores', (context) => {
  const page = (script: string, template: string) => vuePage(script, template);
  const files = {
    'pages/request-post.vue': page(
      "const receipt = ref(null);\nonMounted(async () => {\n  receipt.value = await fetch(new Request('/api/visit', { method: 'POST' }));\n});",
      '<p>{{ receipt }}</p>',
    ),
    'pages/request-get.vue': page(
      "const items = ref(null);\nonMounted(async () => {\n  items.value = await fetch(new Request('/api/items'));\n});",
      '<p>{{ items }}</p>',
    ),
    'pages/nested-then.vue': page(
      "const items = ref(null);\nconst cachedItems = ['cached'];\nonMounted(async () => {\n  items.value = await fetch('/api/ping').then((r) => r.json().then(() => cachedItems));\n});",
      '<p>{{ items }}</p>',
    ),
    'pages/plain-then.vue': page(
      "const items = ref(null);\nonMounted(async () => {\n  items.value = await fetch('/api/items').then((r) => r.json());\n});",
      '<p>{{ items }}</p>',
    ),
    'pages/and.vue': page(
      "const items = ref(null);\nconst cachedItems = ['cached'];\nonMounted(async () => {\n  items.value = (await fetch('/api/ping')) && cachedItems;\n});",
      '<p>{{ items }}</p>',
    ),
    'pages/or.vue': page(
      "const items = ref(null);\nonMounted(async () => {\n  items.value = (await fetch('/api/items')) || null;\n});",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/or.vue', 4],
    ['pages/plain-then.vue', 4],
    ['pages/request-get.vue', 4],
  ]);
});

test('nuxt metadata follows nested layouts, dynamic layouts, page hosts and absolute source directories', (context) => {
  const files = {
    'pages/named-layout.vue': vuePage("definePageMeta({ layout: 'desktop-default' });"),
    'layouts/desktop/default.vue': vuePage("useHead({ title: 'Desktop' });", '<slot />'),
    'layouts/default.vue': vuePage("useHead({ title: 'Site' });", '<slot />'),
    'pages/dynamic-layout.vue': vuePage("const current = 'plain';\ndefinePageMeta({ layout: current });"),
    'pages/nested-content.vue': vuePage(
      'definePageMeta({ layout: false });\nconst x = 1;',
      '<h1>Shop</h1><NuxtPage />',
    ),
    'pages/nested-host.vue': vuePage('definePageMeta({ layout: false });\nconst y = 1;', '<main><NuxtPage /></main>'),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-missing-route-metadata'), [
    ['pages/dynamic-layout.vue', 2],
    ['pages/nested-content.vue', 2],
  ]);
  // Nuxt resolves `srcDir` against the project root, so an absolute value names the same pages as a relative one.
  const root = tempProject(context, {
    'tsconfig.json': config,
    'package.json': nuxtPackage,
    'src/pages/index.vue': vuePage('const x = 1;'),
  });
  const sourceDirectory = path.join(root, 'src').replaceAll('\\', '/');
  fs.writeFileSync(
    path.join(root, 'nuxt.config.ts'),
    `export default defineNuxtConfig({ srcDir: '${sourceDirectory}' });\n`,
  );
  const output = analyze({ project: path.join(root, 'tsconfig.json'), files: [] });
  assert.ok('findings' in output);
  assert.deepEqual(
    output.findings
      .filter((finding) => finding.ruleId === 'nuxt-missing-route-metadata')
      .map((finding) => [path.relative(root, finding.file ?? '').replaceAll('\\', '/'), finding.line]),
    [['src/pages/index.vue', 2]],
  );
});

test('nuxt nested-page markup is stripped without leaving a rebuilt script tag', (context) => {
  // A chained multi-character replacement rebuilds text from the parts its removals join, so a nested input such as
  // `<scr<script>ipt>` only partly disappears. The linear scan must leave no executable markup behind.
  for (const markup of ['<scr<script>ipt>', '<<!-- -->script>', '<NuxtPage /><scr<script>ipt>']) {
    const sanitized = stripHtmlTags(markup);
    assert.doesNotMatch(sanitized, /<\s*\/?\s*script/i);
    assert.doesNotMatch(sanitized, /<[^>]*>/);
  }
  assert.equal(stripHtmlTags('<h1>Shop</h1>'), 'Shop');
  // Markup that only partly disappears is content of the page's own, so it still needs a title; a page that only hosts
  // its nested routes does not.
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

test('nuxt route rules match a prefixed wildcard for the route and its children', (context) => {
  const page = vuePage(
    "const items = ref([]);\nonMounted(async () => { items.value = await $fetch('/api/items'); });",
    '<p>{{ items }}</p>',
  );
  const files = {
    'nuxt.config.ts': "export default defineNuxtConfig({ routeRules: { '/shop/*': { ssr: false } } });",
    'pages/shop/item.vue': page,
    'pages/shop/index.vue': page,
    'pages/about.vue': page,
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [['pages/about.vue', 3]]);
});

test('nuxt-fetch-waterfall reads setup code, skips client-only components and resets on declaration writes', (context) => {
  const awaits = "const { data: a } = await useFetch('/api/a');\nconst { data: b } = await useFetch('/api/b');";
  const files = {
    'pages/setup.vue': vuePage(awaits),
    'pages/plain.vue': plainVuePage(awaits),
    'components/Weather.client.vue': vuePage(awaits),
    'components/Imported.client.vue': vuePage(awaits),
    'pages/direct-import.vue': vuePage(
      "import Weather from '../components/Imported.client.vue';\nconst weather = Weather;",
      '<Weather />',
    ),
    'pages/assigned.vue': vuePage(
      "let authorId: string | undefined;\nconst { data: post } = await useFetch('/api/post');\nconst assigned = (authorId = post.value.authorId);\nconst { data: author } = await useFetch(`/api/authors/${authorId}`);",
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-fetch-waterfall'), [
    ['components/Imported.client.vue', 3],
    ['pages/setup.vue', 3],
  ]);
});

test('svelte rules read runes mode, aliased ssr exports and each fallbacks', (context) => {
  const fetchItems =
    "import { onMount } from 'svelte';\nexport let data;\nconst rows = [1];\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });";
  const files = {
    'src/routes/+layout.svelte': '<svelte:head><title>Site</title></svelte:head><slot />',
    'src/routes/runes/+page.svelte':
      "<svelte:options runes={true} />\n<script lang=\"ts\">\nimport { onMount } from 'svelte';\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });\n</script>\n\n<p>{items}</p>\n",
    'src/routes/aliased/+page.ts': 'const appSsr = false;\nexport { appSsr as ssr };\n',
    'src/routes/aliased/+page.svelte': sveltePage(fetchItems, '<p>{items}</p>'),
    'src/routes/fallback/+page.ts': 'export function load() { return { title: "Loaded" }; }',
    'src/routes/fallback/+page.svelte': sveltePage(
      fetchItems,
      '{#each [] as data}<p>{data}</p>{:else}<h1>{data.title}</h1>{/each}<aside>{items.length} extra</aside>',
    ),
    'src/routes/masked/+page.ts': 'export function load() { return { title: "Loaded" }; }',
    'src/routes/masked/+page.svelte': sveltePage(
      fetchItems,
      '{#each [] as data}<p>{data}</p>{/each}<aside>{items.length} extra</aside>',
    ),
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-client-fetched-page-content'), [
    ['src/routes/masked/+page.svelte', 6],
  ]);
});

test('a setup append keeps the prefilled state the server renders', (context) => {
  const files = {
    'pages/append.vue': vuePage(
      "const items = ref([]);\nitems.value = ['Server item'];\nitems.value.push('Another server item');\nonMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
    'pages/cleared.vue': vuePage(
      "const items = ref([]);\nitems.value = ['Server item'];\nitems.value = [];\nonMounted(async () => { items.value = await $fetch('/api/items'); });",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [
    ['pages/cleared.vue', 5],
  ]);
});

test('mount callback bindings resolve to their declarations, not to a same-named top-level helper', (context) => {
  const files = {
    'pages/named.vue': vuePage(
      "const items = ref([]);\nonMounted(populate);\nasync function populate() {\n  items.value = await $fetch('/api/items');\n}",
      '<p>{{ items }}</p>',
    ),
    'pages/shadowed.vue': vuePage(
      "const items = ref([]);\nasync function populate() {\n  items.value = await $fetch('/api/items');\n}\nfunction register(populate: () => Promise<void>) {\n  onMounted(populate);\n}\nregister(() => {});",
      '<p>{{ items }}</p>',
    ),
  };
  assert.deepEqual(findings(context, nuxtPackage, files, 'nuxt-client-fetched-page-content'), [['pages/named.vue', 5]]);
});

test('large svelte markup keeps reading rendered state but still excludes event handlers', (context) => {
  const script =
    "import { onMount } from 'svelte';\nlet items: string[] = [];\nonMount(async () => { items = await (await fetch('/api/items')).json(); });";
  const filler = Array.from({ length: 600 }, () => '<p>{items.length}</p>').join('');
  const files = {
    'src/routes/large/+page.svelte': sveltePage(
      script,
      `${filler}<button on:click={() => items.length}>Refresh</button>`,
    ),
    'src/routes/events/+page.svelte': sveltePage(script, '<button on:click={() => items.length}>Refresh</button>'),
  };
  assert.deepEqual(findings(context, kitPackage, files, 'svelte-client-fetched-page-content'), [
    ['src/routes/large/+page.svelte', 4],
  ]);
});

test('a new scan reads package manifests changed since the previous scan', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': config,
    'package.json': '{"dependencies":{"vue":"*"}}',
    'pages/index.vue': vuePage('const x = 1;', '<p>{{ x }}</p>'),
  });
  const project = path.join(root, 'tsconfig.json');
  const reported = () => {
    const output = analyze({ project, files: [] });
    assert.ok('findings' in output);
    return output.findings.filter((finding) => finding.ruleId === 'nuxt-missing-route-metadata').length;
  };
  assert.equal(reported(), 0);
  fs.writeFileSync(path.join(root, 'package.json'), nuxtPackage);
  assert.equal(reported(), 1);
  fs.writeFileSync(path.join(root, 'package.json'), '{"dependencies":{"vue":"*"}}');
  assert.equal(reported(), 0);
});

test('the Nuxt fix examples keep the request context and need no robots module', () => {
  const waterfall = standaloneExamples['nuxt-fetch-waterfall'];
  assert.ok(waterfall);
  // Relative `useFetch` calls forward SSR request headers and cookies; raw `$fetch` calls do not.
  assert.match(waterfall.code, /Promise\.all\(\[/);
  assert.doesNotMatch(waterfall.code, /\$fetch/);
  assert.match(waterfall.note ?? '', /request headers/i);
  const noindex = standaloneExamples['nuxt-sitewide-noindex'];
  assert.ok(noindex);
  // `site.indexable` only works with a robots module; the meta tag needs none.
  assert.doesNotMatch(noindex.code, /indexable/);
  assert.match(noindex.code, /app: \{/);
  assert.match(noindex.code, /name: 'robots'/);
  // The example must apply `noindex` only outside production, not merely mention the environment.
  assert.match(noindex.code, /process\.env\.NUXT_ENV === 'production'\s*\?\s*\[\]\s*:/);
});
