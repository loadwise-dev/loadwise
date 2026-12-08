import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';
import test from 'node:test';
import { decodeSvelteAttributePrefix } from '../../lib/accessibility/template-binding-scope.js';
import { scanProjectFiles } from '../../lib/security/files/index.js';
import { checkTemplateUrlBindings } from '../../lib/security/files/template-url-bindings.js';
import { tempProject } from '../shared/temp-project.js';

function reported(file: string, lines: string[]) {
  return checkTemplateUrlBindings(file, lines.join('\n')).map(({ line, contextualReason }) => ({
    line,
    contextual: contextualReason !== undefined,
  }));
}

test('Vue URL bindings report route query values and contextual unknown values', () => {
  const findings = reported('Links.vue', [
    '<script setup>',
    "import { useRoute } from 'vue-router';",
    'const route = useRoute();',
    '</script>',
    '<template>',
    '  <a :href="$route.query.next">Continue</a>',
    '  <a v-bind:href="String(route.query.back)">Back</a>',
    '  <a :href="link.url">Open</a>',
    '  <iframe :src="embedUrl"></iframe>',
    '  <form :action="target"><button :formaction="alt">Go</button></form>',
    '  <a :href="cond ? link : \'/home\'">Maybe</a>',
    '</template>',
  ]);
  assert.deepEqual(findings, [
    { line: 6, contextual: false },
    { line: 7, contextual: false },
    { line: 8, contextual: true },
    { line: 9, contextual: true },
    { line: 10, contextual: true },
    { line: 10, contextual: true },
    { line: 11, contextual: true },
  ]);
});

test('Vue URL bindings with a constant scheme or path start, or outside URL sinks, stay quiet', () => {
  const findings = reported('Safe.vue', [
    '<template>',
    '  <a href="/static">Static</a>',
    '  <a :href="\'/users/\' + user.id">User</a>',
    '  <a :href="`/users/${user.id}`">User</a>',
    '  <a :href="`https://example.com/${path}`">External</a>',
    '  <a :href="\'mailto:\' + email">Mail</a>',
    '  <a :href="sanitizeUrl(link)">Clean</a>',
    '  <a :href="localePath(\'/about\')">About</a>',
    '  <img :src="avatar" />',
    '  <RouterLink :to="link">Route</RouterLink>',
    '  <NuxtLink :href="link">Nuxt</NuxtLink>',
    '  <div v-pre><a :href="raw">Raw</a></div>',
    '  <a :title="link" :class="{ active: link }">Title</a>',
    '  <a :href="DOCS_BASE_URL">Docs</a>',
    `  <a :href="$t('links.docs')">Docs</a>`,
    '  <a :href="router.resolve(item.route).href">Item</a>',
    '</template>',
  ]);
  assert.deepEqual(findings, []);
});

test('route query reads without router evidence stay contextual in Vue', () => {
  const findings = reported('Plain.vue', ['<template>', '  <a :href="route.query.next">Next</a>', '</template>']);
  assert.deepEqual(findings, [{ line: 2, contextual: true }]);
});

test('a javascript: start with a bound rest, translation lookups of bound keys and look-alike sanitizers report', () => {
  const findings = reported('Script.vue', [
    '<template>',
    `  <a :href="'javascript:open(' + item.id + ')'">Open</a>`,
    '  <a :href="`javascript:${handler}`">Run</a>',
    '  <a :href="$t($route.query.label)">Label</a>',
    '  <a :href="t(link.key)">Key</a>',
    '  <a :href="doNotSanitize(link)">Raw</a>',
    `  <a :href="'javascript:void(0)'">Static</a>`,
    `  <a :href="t('links.docs')">Docs</a>`,
    `  <a :href="'vbscript:' + code">Legacy</a>`,
    `  <iframe :src="'data:text/html,' + html"></iframe>`,
    `  <a :href="'data:text/csv;charset=utf-8,' + csv">Download</a>`,
    '</template>',
  ]);
  assert.deepEqual(findings, [
    { line: 2, contextual: true },
    { line: 3, contextual: true },
    { line: 4, contextual: false },
    { line: 5, contextual: true },
    { line: 6, contextual: true },
    { line: 9, contextual: true },
    { line: 10, contextual: true },
  ]);
});

test('Svelte URL attributes report page search parameters and contextual unknown values', () => {
  const findings = reported('Links.svelte', [
    '<script>',
    "  import { page } from '$app/state';",
    '  let { link, embed } = $props();',
    '</script>',
    "<a href={page.url.searchParams.get('next')}>Continue</a>",
    '<a href="{link}">Open</a>',
    '<a {href}>Short</a>',
    '<iframe src={embed} title="Embed"></iframe>',
    '<a href={link.url ?? "/"} on:click={() => count > 1}>Fallback</a>',
  ]);
  assert.deepEqual(findings, [
    { line: 5, contextual: false },
    { line: 6, contextual: true },
    { line: 7, contextual: true },
    { line: 8, contextual: true },
    { line: 9, contextual: true },
  ]);
});

test('Svelte URL attributes with a constant start or $app/paths values stay quiet', () => {
  const findings = reported('Safe.svelte', [
    '<script>',
    "  import { base, resolve } from '$app/paths';",
    '</script>',
    '<a href="/static">Static</a>',
    '<a href="/users/{user.id}">User</a>',
    '<a href="mailto:{email}">Mail</a>',
    '<a href="{base}/about">About</a>',
    "<a href={resolve('/blog')}>Blog</a>",
    '<a href={`/posts/${slug}`}>Post</a>',
    '<img src={avatar} alt="" />',
    '<Link href={link}>Component</Link>',
  ]);
  assert.deepEqual(findings, []);
});

test('the project file scan reports template-javascript-url on components only', (context) => {
  const root = tempProject(context, {
    'Profile.vue': '<template>\n  <a :href="profile.website">Site</a>\n</template>',
    'Profile.svelte': '<a href={profile.website}>Site</a>',
    'Preprocessed.vue': '<template lang="pug">a(:href="profile.website") Site</template>',
  });
  const findings = scanProjectFiles([root]).findings.filter(({ ruleId }) => ruleId === 'template-javascript-url');
  assert.deepEqual(
    findings.map(({ file, line }) => `${path.basename(file ?? '')}:${line}`),
    ['Profile.svelte:1', 'Profile.vue:2'],
  );
  assert.ok(findings.every(({ contextualReason }) => contextualReason));
});

test('tracked components are checked for URL bindings even when the raw HTML rule is off', (context) => {
  const root = tempProject(
    context,
    { 'Profile.vue': '<template>\n  <a :href="profile.website">Site</a>\n</template>' },
    { isolate: false, prefix: 'loadwise-js-url-' },
  );
  spawnSync('git', ['-C', root, 'init', '-q']);
  spawnSync('git', ['-C', root, 'add', '-f', '.']);
  const findings = scanProjectFiles([root], { shouldCheckMarkup: () => false }).findings;
  assert.deepEqual(
    findings.map(({ ruleId, line }) => `${ruleId}:${line}`),
    ['template-javascript-url:2'],
  );
});

test('Svelte decodes literal attribute text before deciding whether it fixes the URL scheme', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<a href="&#9;{profile.website}">Profile</a>',
      '<a href="&#47;{profile.website}">Profile</a>',
      '<a href="&lbrace;profile.website&rbrace;">Profile</a>',
      '<a href="&lbrace;literal&rbrace;{profile.website}">Profile</a>',
    ]),
    [{ line: 1, contextual: true }],
  );
});

test('Svelte literal URL text decodes the characters that affect scheme classification', () => {
  assert.equal(decodeSvelteAttributePrefix('https&colon;&sol;&sol;example.com'), 'https://example.com');
  assert.equal(decodeSvelteAttributePrefix('&Unknown;&Tab;&NewLine;'), '&Unknown;\t\n');
});

test('the URL binding rule accounts for skipped components even when raw HTML analysis is off', (context) => {
  const largeText = ' '.repeat((1 << 20) + 1);
  const root = tempProject(
    context,
    {
      'Large.vue': largeText,
      'Large.html': largeText,
      'Malformed.vue': '<template :href="profile.website"',
      'NoTemplate.vue': '<script>const href = "/help";</script>',
      'Links.html': '<a href={profile.website}>Profile</a>',
      'Preprocessed.vue': '<template lang="pug">a(:href="profile.website") Profile</template>',
    },
    { isolate: false },
  );
  const enabled = scanProjectFiles([root], { shouldCheckMarkup: () => false });
  assert.deepEqual(
    enabled.findings.filter(({ ruleId }) => ruleId === 'template-javascript-url'),
    [],
  );
  const skippedByName = new Map(enabled.skippedFiles?.map(({ file, reason }) => [path.basename(file), reason]));
  assert.deepEqual([...skippedByName.keys()].sort(), ['Large.vue', 'Malformed.vue', 'Preprocessed.vue']);
  assert.match(skippedByName.get('Large.vue') ?? '', /exceeds the 1 MiB analysis limit/);
  assert.match(skippedByName.get('Malformed.vue') ?? '', /unterminated opening tag/);
  assert.match(skippedByName.get('Preprocessed.vue') ?? '', /unsupported preprocessor lang="pug"/);

  const disabled = scanProjectFiles([root], {
    shouldCheckMarkup: () => false,
    shouldCheckUrlBindings: () => false,
  });
  assert.deepEqual(disabled.skippedFiles ?? [], []);
});

test('Svelte URL bindings look past empty literal expressions to the first dynamic expression', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<a href="{\'\'}{profile.website}">Profile</a>',
      '<a href="{\'/\'}{profile.website}">Profile</a>',
    ]),
    [{ line: 1, contextual: true }],
  );
});

test('Vue template literal bindings look past empty literal expressions', () => {
  assert.deepEqual(
    reported('Links.vue', [
      '<template>',
      '  <a :href="`${\'\'}${profile.website}`">Profile</a>',
      '  <a :href="`${\'/\'}${profile.website}`">Profile</a>',
      '</template>',
    ]),
    [{ line: 2, contextual: true }],
  );
});

test('Vue URL bindings inspect a single inline attribute spread without competing keys', () => {
  assert.deepEqual(
    reported('Links.vue', [
      '<template>',
      '  <a v-bind="{ href: profile.website }">Profile</a>',
      '  <a v-bind="{ href: profile.website }" href="/help">Help</a>',
      '  <a href="/help" v-bind="{ href: profile.website }">Help</a>',
      '  <a v-bind="{ href: profile.website }" :[attribute]="link">Profile</a>',
      '  <div v-bind="{ href: profile.website }">Profile</div>',
      '  <a v-bind="{ href: profile.website }" v-bind.prop="{ href: \'/help\' }">Help</a>',
      '  <a v-bind.prop="{ href: \'/help\' }" v-bind="{ href: profile.website }">Help</a>',
      '</template>',
    ]),
    [{ line: 2, contextual: true }],
  );
});

test('Svelte URL bindings honor later attributes around an inline literal spread', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<a {...{ href: profile.website }}>Profile</a>',
      '<a {...{ href: profile.website }} href="/help">Help</a>',
      '<a href="/help" {...{ href: profile.website }}>Profile</a>',
      '<a {...{ href: profile.website }} {...overrides}>Profile</a>',
      '<a {...{ href: profile.website, href: "/help" }}>Help</a>',
    ]),
    [
      { line: 1, contextual: true },
      { line: 3, contextual: true },
    ],
  );
});

test('SvelteKit URL binding evidence comes from the named runtime imports', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<script lang="ts">',
      "  import { navigating, page as activePage } from '$app/state';",
      "  import { page as legacyPage } from '$app/stores';",
      "  import { type page as PageType } from '$app/state';",
      "  import { type resolve as resolveType, resolve as resolveRoute } from '$app/paths';",
      "  // import { asset as fromComment } from '$app/paths';",
      '</script>',
      "<a href={activePage.url.searchParams.get('next')}>Current</a>",
      "<a href={$legacyPage.url.searchParams.get('next')}>Legacy</a>",
      "<a href={page.url.searchParams.get('next')}>Local</a>",
      "<a href={legacyPage.url.searchParams.get('next')}>Raw store</a>",
      "<a href={PageType.url.searchParams.get('next')}>Type only</a>",
      "<a href={resolveRoute('/help')}>Resolved</a>",
      '<a href={resolveType(profile.website)}>Type only</a>',
      '<a href={fromComment(profile.website)}>Comment</a>',
      "<a href={String(activePage.url.searchParams.getAll('next'))}>All</a>",
      '<a href={profile.resolveRoute(profile.website)}>Same name</a>',
    ]),
    [
      { line: 8, contextual: false },
      { line: 9, contextual: false },
      { line: 10, contextual: true },
      { line: 11, contextual: true },
      { line: 12, contextual: true },
      { line: 14, contextual: true },
      { line: 15, contextual: true },
      { line: 16, contextual: false },
      { line: 17, contextual: true },
    ],
  );
});

test('Svelte markup comments and script strings do not declare a route import', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      "<!-- import { page } from '$app/state'; -->",
      '<script>',
      '  const note = "import { page } from \'$app/state\';";',
      '</script>',
      "<a href={page.url.searchParams.get('next')}>Local</a>",
    ]),
    [{ line: 5, contextual: true }],
  );
});

test('an imported SvelteKit base may be empty before a dynamic URL value', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<script>',
      "  import { base as appBase } from '$app/paths';",
      "  import { page } from '$app/state';",
      '</script>',
      "<a href={appBase + page.url.searchParams.get('next')}>Joined</a>",
      "<a href={`${appBase}${page.url.searchParams.get('next')}`}>Interpolated</a>",
      '<a href="{appBase}{page.url.searchParams.get(\'next\')}">Attribute text</a>',
      '<a href={appBase}>Base</a>',
      "<a href={appBase + '/help'}>Path</a>",
      "<a href={`${appBase}/${page.url.searchParams.get('next')}`}>Template path</a>",
      '<a href="{appBase}/{page.url.searchParams.get(\'next\')}">Attribute path</a>',
    ]),
    [
      { line: 5, contextual: false },
      { line: 6, contextual: false },
      { line: 7, contextual: false },
    ],
  );
});
