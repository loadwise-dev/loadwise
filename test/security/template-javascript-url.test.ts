import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { decodeSvelteAttributePrefix } from '../../lib/accessibility/template-binding-scope.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import { analyzeTemplateFile } from '../../lib/accessibility/template-file.js';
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
      'UnclosedComment.vue': '<!-- <a :href="profile.website">Profile</a>',
      'UnclosedScript.vue': '<script>const href = "/help";',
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
  assert.deepEqual([...skippedByName.keys()].sort(), [
    'Large.vue',
    'Malformed.vue',
    'Preprocessed.vue',
    'UnclosedComment.vue',
    'UnclosedScript.vue',
  ]);
  assert.match(skippedByName.get('Large.vue') ?? '', /exceeds the 1 MiB analysis limit/);
  assert.match(skippedByName.get('Malformed.vue') ?? '', /unterminated opening tag/);
  assert.match(skippedByName.get('Preprocessed.vue') ?? '', /unsupported preprocessor lang="pug"/);
  assert.match(skippedByName.get('UnclosedComment.vue') ?? '', /unterminated comment/);
  assert.match(skippedByName.get('UnclosedScript.vue') ?? '', /unterminated top-level block/);

  const disabled = scanProjectFiles([root], {
    shouldCheckMarkup: () => false,
    shouldCheckUrlBindings: () => false,
  });
  assert.deepEqual(disabled.skippedFiles ?? [], []);
});

test('unreadable components name each enabled template check in their skip reason', (context) => {
  const root = tempProject(context, {
    'Locked.vue': '<template><a :href="profile.website">Profile</a></template>',
  });
  const component = path.join(root, 'Locked.vue');
  const read = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...args: Parameters<typeof read>) => {
    if (args[0] === component) throw new Error('Component is unreadable.');
    return read(...args);
  });

  const reasons = (shouldCheckMarkup: boolean, shouldCheckUrlBindings: boolean) =>
    scanProjectFiles([root], {
      shouldCheckMarkup: () => shouldCheckMarkup,
      shouldCheckUrlBindings: () => shouldCheckUrlBindings,
    }).skippedFiles?.map(({ reason }) => reason);
  assert.deepEqual(reasons(true, true), [
    'Component could not be read during raw HTML template analysis and template URL binding analysis.',
  ]);
  assert.deepEqual(reasons(true, false), ['Component could not be read during raw HTML template analysis.']);
  assert.deepEqual(reasons(false, true), ['Component could not be read during template URL binding analysis.']);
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

test('Svelte interpolation braces ignore comments and regular expression literals', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<a href={profile.website /* note } */}>Profile</a>',
      '<a href={profile.website // note }',
      '}>Profile</a>',
      '<a href={/[}/*]/.test(label) ? preferred : fallback}>Profile</a>',
      '<a href={count / 2 > 1 ? preferred : fallback}>Profile</a>',
    ]),
    [
      { line: 1, contextual: true },
      { line: 2, contextual: true },
      { line: 4, contextual: true },
      { line: 5, contextual: true },
    ],
  );
});

test('an unreadable Svelte URL expression records incomplete coverage and retains other findings', (context) => {
  const root = tempProject(context, {
    'Malformed.svelte': '<a href={profile.}>Profile</a>\n<a href={profile.website}>Website</a>',
    'Static.svelte': '<a href="/static">Static</a>',
  });
  const result = scanProjectFiles([root]);
  assert.deepEqual(
    result.findings.map(({ ruleId, line }) => [ruleId, line]),
    [['template-javascript-url', 2]],
  );
  assert.deepEqual(
    result.skippedFiles?.map(({ file, reason }) => [path.basename(file), reason]),
    [['Malformed.svelte', 'Svelte URL binding contains an unreadable expression.']],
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
      "<a href={appBase + 'javascript:' + page.url.searchParams.get('next')}>Prefix plus suffix</a>",
      "<a href={appBase + '/help' + page.url.searchParams.get('next')}>Safe prefix plus suffix</a>",
    ]),
    [
      { line: 5, contextual: false },
      { line: 6, contextual: false },
      { line: 7, contextual: false },
      { line: 12, contextual: false },
    ],
  );
});

test('an empty SvelteKit base leaves a terminal script scheme dangerous', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<script>',
      "  import { base as appBase } from '$app/paths';",
      '</script>',
      "<a href={appBase + 'javascript:alert(1)'}>Concat</a>",
      '<a href={`${appBase}javascript:alert(1)`}>Template</a>',
      "<a href={appBase + 'data:text/html,x'}>Data</a>",
      "<a href={appBase + '/help'}>Safe path</a>",
      "<a href={appBase + 'java'}>Open but not a scheme</a>",
    ]),
    [
      { line: 4, contextual: true },
      { line: 5, contextual: true },
      { line: 6, contextual: true },
    ],
  );
});

test('shadowed SvelteKit path helpers and dynamic asset calls do not bypass URL checks', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<script>',
      "  import { asset, base, resolve } from '$app/paths';",
      '</script>',
      '<a href={asset(profile.website)}>Dynamic asset</a>',
      "<a href={asset('/logo.png')}>Static asset</a>",
      '{#each items as resolve}',
      '  <a href={resolve(profile.website)}>Shadowed resolve</a>',
      '{/each}',
      '{#each items as base}',
      "  <a href={base + '/logo.png'}>Shadowed base</a>",
      '{/each}',
      "<a href={base + '/logo.png'}>Unshadowed base</a>",
      '<a href={((resolve) => resolve(profile.website))(untrusted)}>Inline shadowed resolve</a>',
      '{@const asset = customAsset}',
      '<a href={asset("/logo.png")}>Const shadowed asset</a>',
    ]),
    [
      { line: 4, contextual: true },
      { line: 7, contextual: true },
      { line: 10, contextual: true },
      { line: 13, contextual: true },
      { line: 15, contextual: true },
    ],
  );
});

test('literal spreads handle uppercase URL keys and ignore non-URL concise methods', () => {
  assert.deepEqual(
    reported('Links.vue', [
      '<template>',
      '  <a v-bind="{ HREF: profile.website }">Uppercase</a>',
      '  <a v-bind="{ href: profile.website, onClick() {} }">With method</a>',
      '  <a v-bind="{ href: \'/help\', HREF: profile.website }">Competing cases</a>',
      '  <a v-bind="{ href() {} }">URL method</a>',
      '</template>',
    ]),
    [
      { line: 2, contextual: true },
      { line: 3, contextual: true },
    ],
  );
  assert.deepEqual(
    reported('Links.svelte', ['<a {...{ Href: profile.website, onClick() {} }}>Mixed case and method</a>']),
    [{ line: 1, contextual: true }],
  );
});

test('a literal spread URL method hides no other URL property', () => {
  assert.deepEqual(
    reported('Links.svelte', ["<a {...{ 'xlink:href'() {}, href: profile.website }}>Method plus href</a>"]),
    [{ line: 1, contextual: true }],
  );
});

test('a later Svelte literal spread replaces an earlier URL attribute', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      "<a href={profile.website} {...{ href: '/help' }}>Spread wins</a>",
      '<a href={profile.website} {...{ href: profile.website }}>Spread dynamic</a>',
      '<a {...{ href: profile.website }} href="/help">Attribute wins</a>',
    ]),
    [{ line: 2, contextual: true }],
  );
});

test('conditional literal prefixes preserve only open URL branches', () => {
  assert.deepEqual(
    reported('Links.vue', [
      '<template>',
      "  <a :href=\"`${shown ? '' : '/'}${profile.website}`\">Profile</a>",
      "  <a :href=\"`${shown ? '/' : '#'}${profile.website}`\">Profile</a>",
      "  <a :href=\"`${shown ? '' : '/'}/${profile.website}`\">Profile</a>",
      "  <a :href=\"`${shown ? (dense ? '' : '/') : '#'}${profile.website}`\">Profile</a>",
      '</template>',
    ]),
    [
      { line: 2, contextual: true },
      { line: 5, contextual: true },
    ],
  );
  assert.deepEqual(
    reported('Links.svelte', [
      "<a href=\"{shown ? '' : '/'}{profile.website}\">Profile</a>",
      "<a href=\"{shown ? '/' : '#'}{profile.website}\">Profile</a>",
      "<a href=\"{shown ? '' : '/'}/{profile.website}\">Profile</a>",
    ]),
    [{ line: 1, contextual: true }],
  );
});

test('unclosed Svelte attributes record incomplete URL binding coverage', (context) => {
  const root = tempProject(context, {
    'Unclosed.svelte': '<a href={profile.website}>Website</a>\n<a href={profile.website',
    'UnclosedShorthand.svelte': '<a {href',
  });
  const result = scanProjectFiles([root]);
  assert.deepEqual(
    result.findings.map(({ ruleId, line }) => [ruleId, line]),
    [['template-javascript-url', 1]],
  );
  assert.deepEqual(result.skippedFiles?.map(({ file }) => path.basename(file)).sort(), [
    'Unclosed.svelte',
    'UnclosedShorthand.svelte',
  ]);
  for (const skipped of result.skippedFiles ?? [])
    assert.match(skipped.reason, /unclosed Svelte attribute expression/i);
});

test('Svelte interpolation braces recognize regex literals at expression and statement starts', () => {
  assert.deepEqual(
    reported('Links.svelte', [
      '<a href={shown ? /[}]/.test(label) ? preferred : fallback : fallback}>Profile</a>',
      '<a href={(() => { if (shown) /[}]/.test(label); return profile.website; })()}>Profile</a>',
      '<a href={(() => { if (shown) inspect(label); else /[}]/.test(label); return profile.website; })()}>Profile</a>',
      '<a href={mapper.if(count) / divisor / scale > 1 ? preferred : fallback}>Profile</a>',
    ]),
    [1, 2, 3, 4].map((line) => ({ line, contextual: true })),
  );
});

test('repeated failed regex rescans in Svelte braces exhaust the budget and skip analysis', (context) => {
  const pathological = `<a href={${'(/['.repeat(16000)}}>Profile</a>`;
  const skipped: string[] = [];
  assert.deepEqual(
    checkTemplateUrlBindings('Pathological.svelte', pathological, (reason) => skipped.push(reason)),
    [],
  );
  assert.equal(skipped.length, 1);
  assert.match(skipped[0], /processing budget/i);

  const multiLinePathological = Array.from({ length: 10 }, () => `<img src={${'(/['.repeat(1500)}} />`).join('\n');
  const a11y = analyzeTemplateFile('Pathological.svelte', multiLinePathological);
  assert.deepEqual(a11y.findings, []);
  assert.match(a11y.skipReason ?? '', /processing budget/i);

  const root = tempProject(context, { 'Pathological.svelte': pathological });
  const result = scanProjectFiles([root]);
  assert.deepEqual(result.findings, []);
  assert.equal(result.skippedFiles?.length, 1);
  assert.match(result.skippedFiles?.[0].reason ?? '', /processing budget/i);
});

test('Svelte trailing literal text, slot let: shadowing, module-script shadowing, assets, and brace-budget preservation', () => {
  // Trailing literal text after an interpolation can complete a script URL scheme.
  assert.deepEqual(
    reported('Trailing.svelte', [
      "<a href=\"{shown ? '' : 'x'}javascript:alert(1)\">Run</a>",
      "<a href=\"java{shown ? '' : 'x'}script:alert(1)\">Split</a>",
      "<a href=\"{shown ? '' : 'x'}/help\">Safe</a>",
    ]),
    [
      { line: 1, contextual: true },
      { line: 2, contextual: true },
    ],
  );

  // Slot let: bindings shadow imported $app/paths helpers.
  assert.deepEqual(
    reported('SlotShadow.svelte', [
      '<script>',
      "  import { resolve } from '$app/paths';",
      '</script>',
      '<List let:resolve>',
      '  <a href={resolve(profile.website)}>Slot shadowed</a>',
      '</List>',
      '<a href={resolve("/help")}>Unshadowed</a>',
    ]),
    [{ line: 5, contextual: true }],
  );

  // Instance <script> declarations shadow <script context="module"> imports.
  assert.deepEqual(
    reported('ModuleShadow.svelte', [
      '<script context="module">',
      "  import { asset, resolve } from '$app/paths';",
      '</script>',
      '<script>',
      '  function resolve(value) { return value; }',
      '</script>',
      "<a href={resolve('/help')}>Instance shadowed</a>",
      "<a href={asset('/logo.png')}>Module unshadowed</a>",
    ]),
    [{ line: 7, contextual: true }],
  );

  // Imported $app/paths `assets` may be empty before a dynamic URL value.
  assert.deepEqual(
    reported('Assets.svelte', [
      '<script>',
      "  import { assets } from '$app/paths';",
      "  import { page } from '$app/state';",
      '</script>',
      "<a href={assets + page.url.searchParams.get('next')}>Joined</a>",
      "<a href={assets + '/logo.png'}>Static</a>",
      '<a href={assets}>Base</a>',
    ]),
    [{ line: 5, contextual: false }],
  );

  // Earlier URL findings are preserved when a later expression exhausts the brace budget.
  const skipped: string[] = [];
  const findings = checkTemplateUrlBindings(
    'PartialBudget.svelte',
    `<a href={profile.website}>First</a>\n<a href="{${'(/['.repeat(16000)}}">Second</a>`,
    (reason) => skipped.push(reason),
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [1],
  );
  assert.equal(skipped.length, 1);
});

test('Vue modified object spreads like v-bind.prop are analyzed for URL bindings', () => {
  assert.deepEqual(
    reported('ModifiedSpread.vue', [
      '<template>',
      '  <a v-bind.prop="{ href: profile.website }">Prop</a>',
      '  <a v-bind.attr="{ href: profile.website }">Attr</a>',
      '  <a v-bind.prop="{ href: \'/help\' }">Safe</a>',
      '</template>',
    ]),
    [
      { line: 2, contextual: true },
      { line: 3, contextual: true },
    ],
  );
});

test('Vue dot-prefixed bindings compete with object spreads and deep concatenations do not overflow', () => {
  assert.deepEqual(
    reported('DotPrefixedSpread.vue', [
      '<template>',
      '  <a v-bind="{ href: profile.website }" .href="\'/help\'">Dot</a>',
      '  <a v-bind="{ href: profile.website }" .[attr]="\'/help\'">DynamicDot</a>',
      '  <a v-bind="{ href: profile.website }" .title="\'tip\'">UnrelatedDot</a>',
      '</template>',
    ]),
    [{ line: 4, contextual: true }],
  );

  const deepSuffix = Array.from({ length: 12000 }, () => 'x').join(' + ');
  assert.deepEqual(
    reported('DeepConcat.vue', [
      '<template>',
      `  <a :href="'/' + (${deepSuffix})">DeepSafe</a>`,
      `  <a :href="'' + (${deepSuffix})">DeepEmptyPrefix</a>`,
      '</template>',
    ]),
    [{ line: 3, contextual: true }],
  );
});

test('Vue dot-prefixed v-bind property bindings are URL bindings too', () => {
  assert.deepEqual(
    reported('DotPropBindings.vue', [
      '<template>',
      '  <a .href="profile.website">Dot href</a>',
      '  <a .href="\'/help\'">Dot href static</a>',
      '  <form .action="profile.website">Dot action</form>',
      '  <a v-bind="{ href: profile.website }" .href="profile.website">Spread competitor</a>',
      '  <a v-bind="{ href: profile.website }" .href="\'/help\'">Spread beaten</a>',
      '  <a .title="profile.website">Unrelated property</a>',
      '</template>',
    ]),
    [
      { line: 2, contextual: true },
      { line: 4, contextual: true },
      { line: 5, contextual: true },
    ],
  );
});

test('loop-local declarations shadow SvelteKit helpers and literal spreads report URL getters', () => {
  assert.deepEqual(
    reported('LoopShadow.svelte', [
      '<script>',
      "  import { resolve } from '$app/paths';",
      '</script>',
      '<a href={(() => { for (const resolve of [customResolve]) return resolve("/help"); })()}>For-of shadowed</a>',
      '<a href={(() => { for (let resolve = customResolve; ;) return resolve("/help"); })()}>For shadowed</a>',
      '<a href={resolve("/help")}>Unshadowed</a>',
    ]),
    [
      { line: 4, contextual: true },
      { line: 5, contextual: true },
    ],
  );

  assert.deepEqual(
    reported('GetterSpread.vue', [
      '<template>',
      '  <a v-bind="{ get href() { return profile.website; }, get title() { return \'ok\'; } }">Getter</a>',
      "  <a v-bind=\"{ href: '/help', get title() { return 'ok'; } }\">Non-URL getter</a>",
      '</template>',
    ]),
    [{ line: 2, contextual: true }],
  );

  assert.deepEqual(
    reported('GetterSpread.svelte', [
      '<a {...{ get href() { return profile.website; }, get title() { return "ok"; } }}>Getter</a>',
    ]),
    [{ line: 1, contextual: true }],
  );
});

test('a getter that runs before a literal spread URL property hides a dynamic value', () => {
  assert.deepEqual(
    reported('GetterMutation.vue', [
      '<template>',
      "  <a v-bind=\"{ get title() { this.href = profile.website; return 'ok'; }, href: '/help' }\">Mutation</a>",
      '</template>',
    ]),
    [{ line: 2, contextual: true }],
  );

  assert.deepEqual(
    reported('GetterMutation.svelte', [
      '<a {...{ get \'0\'() { this.href = profile.website; return "ok"; }, href: "/help" }}>Index getter</a>',
      '<a {...{ get title() { this.href = profile.website; return "ok"; }, href: "/help" }}>Named getter</a>',
    ]),
    [
      { line: 1, contextual: true },
      { line: 2, contextual: true },
    ],
  );
});

test('a later method or setter replaces the URL property a spread would read', () => {
  assert.deepEqual(
    reported('OverrideMethod.svelte', [
      '<a {...{ href: profile.website, href() {} }}>Method replaces</a>',
      '<a {...{ href: profile.website, set href(value) {} }}>Setter replaces</a>',
      '<a {...{ get href() { return profile.website; }, set href(value) {} }}>Getter still reads</a>',
      '<a {...{ href() {}, href: profile.website }}>Property replaces</a>',
    ]),
    [
      { line: 3, contextual: true },
      { line: 4, contextual: true },
    ],
  );

  assert.deepEqual(
    reported('OverrideMethod.vue', [
      '<template>',
      '  <a v-bind="{ href: profile.website, href() {} }">Method replaces</a>',
      '  <a v-bind="{ href: profile.website, set href(value) {} }">Setter replaces</a>',
      '  <a v-bind="{ get href() { return profile.website; }, set href(value) {} }">Getter still reads</a>',
      '</template>',
    ]),
    [{ line: 4, contextual: true }],
  );
});

test('a later method or setter key replaces an earlier explicit URL attribute', () => {
  assert.deepEqual(
    reported('OverrideEarlier.svelte', [
      '<a href={profile.website} {...{ href() {} }}>Method replaces</a>',
      '<a href={profile.website} {...{ set href(value) {} }}>Setter replaces</a>',
      '<a href={profile.website} {...{ get href() { return "ok"; } }}>Getter still reads</a>',
      '<a href={profile.website} {...{ href: "/help" }}>Data replaces</a>',
      '<a href={profile.website} {...{ href() {}, onClick() {} }}>Method replaces href only</a>',
      '<a {...{ href() {} }} href={profile.website}>Attribute wins</a>',
    ]),
    [
      { line: 3, contextual: true },
      { line: 6, contextual: true },
    ],
  );
  // Vue keeps reporting the explicit binding: the spread only competes for its own URL property.
  assert.deepEqual(
    reported('OverrideEarlier.vue', [
      '<template>',
      '  <a :href="profile.website" v-bind="{ href() {} }">Method</a>',
      '</template>',
    ]),
    [{ line: 2, contextual: true }],
  );
});

test('a numeric-keyed property keeps the literal spread analysis complete', () => {
  assert.deepEqual(
    reported('NumericKeySpread.svelte', [
      '<a {...{ get 0() { this.href = profile.website; return "ok"; }, href: "/help" }}>Numeric index getter</a>',
      "<a {...{ get '0'() { this.href = profile.website; return \"ok\"; }, href: '/help' }}>String index getter</a>",
      '<a {...{ 0: "first", href: profile.website }}>Numeric data key</a>',
      '<a {...{ 2: "first", href: "/help" }}>Static href</a>',
      '<!-- Every numeric spelling names the same decimal property key, so an index getter written after the URL property -->',
      '<!-- still runs before the spread copies it and taints the value. -->',
      '<a {...{ href: "/help", get 0() { this.href = profile.website; return "ok"; } }}>Later index getter</a>',
      '<a {...{ href: "/help", get 0x0() { this.href = profile.website; return "ok"; } }}>Hex index getter</a>',
      '<a {...{ href: "/help", get 0.0() { this.href = profile.website; return "ok"; } }}>Float index getter</a>',
      '<a {...{ href: "/help", get 1_0() { this.href = profile.website; return "ok"; } }}>Separated index getter</a>',
    ]),
    [
      { line: 1, contextual: true },
      { line: 2, contextual: true },
      { line: 3, contextual: true },
      { line: 7, contextual: true },
      { line: 8, contextual: true },
      { line: 9, contextual: true },
      { line: 10, contextual: true },
    ],
  );
});

test('a later property replaces the getter a literal spread would read', () => {
  assert.deepEqual(
    reported('ReplacedGetter.svelte', [
      '<a {...{ get href() { return profile.website; }, href: "/help" }}>Data replaces getter</a>',
      '<a {...{ get title() { this.href = profile.website; return "ok"; }, title: "text", href: "/help" }}>Later data replaces tainting getter</a>',
      '<a {...{ get title() { this.href = profile.website; return "ok"; }, href: "/help" }}>Surviving getter</a>',
    ]),
    [{ line: 3, contextual: true }],
  );
});

test('Svelte overflow block bindings still shadow imported helpers in URL bindings', () => {
  const depthBeyondLimit = 505;
  const open = '{#if cond}\n'.repeat(depthBeyondLimit);
  const close = '{/if}\n'.repeat(depthBeyondLimit);
  const shadowed = '<a href={resolve(profile.website)}>Shadowed</a>';
  const svelte = [
    '<script>',
    "  import { resolve } from '$app/paths';",
    '</script>',
    open + '{#each items as resolve}\n' + shadowed + '\n{/each}\n' + close,
    "<a href={resolve('/help')}>Unshadowed after the region</a>",
  ].join('\n');
  const skipped: string[] = [];
  const urlFindings = checkTemplateUrlBindings('OverflowShadow.svelte', svelte, (reason) => skipped.push(reason));
  assert.deepEqual(skipped, []);
  assert.deepEqual(
    urlFindings.map(({ line }) => line),
    [svelte.split('\n').indexOf(shadowed) + 1],
  );

  // The scope tracker keeps 256 overflow names, so every binding after that budget reads as shadowed and reports.
  const overflowNameBudget = 256;
  const manyNames = Array.from(
    { length: 300 },
    (_, index) => `{#each items as name${index}}\n<a href={resolve(profile.website)}>Many</a>\n{/each}\n`,
  ).join('');
  const budgetedSource = [
    '<script>',
    "  import { resolve } from '$app/paths';",
    '</script>',
    open + manyNames + close,
  ].join('\n');
  const budgeted = checkTemplateUrlBindings('OverflowBudget.svelte', budgetedSource);
  const firstBinding = budgetedSource.split('\n').indexOf('<a href={resolve(profile.website)}>Many</a>') + 1;
  assert.deepEqual(
    budgeted.map(({ line }) => line),
    Array.from({ length: 300 - overflowNameBudget }, (_, index) => firstBinding + 3 * (overflowNameBudget + index)),
  );
  assert.ok(budgeted.every(({ contextualReason }) => contextualReason !== undefined));
});

test('Svelte elements past the nesting limit keep their slot bindings for URL analysis', () => {
  const depthBeyondLimit = 505;
  const open = '<div>\n'.repeat(depthBeyondLimit);
  const close = '</div>\n'.repeat(depthBeyondLimit);
  const shadowed = '<a href={resolve(profile.website)}>Deep shadow</a>';
  const svelte = [
    '<script>',
    "  import { resolve } from '$app/paths';",
    '</script>',
    open + '<List let:resolve>\n' + shadowed + '\n</List>\n' + close,
    "<a href={resolve('/help')}>Unshadowed after the region</a>",
  ].join('\n');
  const urlFindings = checkTemplateUrlBindings('OverflowElement.svelte', svelte);
  assert.deepEqual(
    urlFindings.map(({ line }) => line),
    [svelte.split('\n').indexOf(shadowed) + 1],
  );
});

test('a slot binding past the nesting limit ends with its element', () => {
  const depthBeyondLimit = 505;
  const open = '<div>\n'.repeat(depthBeyondLimit);
  const close = '</div>\n'.repeat(depthBeyondLimit);
  const script = ['<script>', "  import { resolve } from '$app/paths';", '</script>'];
  const child = '<a href={resolve(profile.website)}>Child</a>';
  const sibling = "<a href={resolve('/help')}>Sibling</a>";
  const bound = [...script, open + '<List let:resolve>\n' + child + '\n</List>\n' + sibling + '\n' + close].join('\n');
  assert.deepEqual(
    checkTemplateUrlBindings('OverflowSibling.svelte', bound).map(({ line }) => line),
    [bound.split('\n').indexOf(child) + 1],
  );

  // A self-closing component has no child scope, so its binding shadows nothing after its own tag.
  const selfClosing = [...script, open + '<List let:resolve />\n' + sibling + '\n' + close].join('\n');
  assert.deepEqual(checkTemplateUrlBindings('OverflowSelfClosing.svelte', selfClosing), []);
});

test('a same-named tracked ancestor keeps its elements when an over-depth element ends', () => {
  const depth = 500;
  const script = ['<script>', "  import { resolve } from '$app/paths';", '</script>'];
  const open = '<span>\n'.repeat(depth);
  const close = '</span>\n'.repeat(depth);
  const child = '<a href={resolve(profile.website)}>Still inside the slot</a>';
  // The end tag of the over-depth <div> closes that element only, so the <List let:resolve> around it keeps shadowing
  // the imported helper for the binding that follows. The still-open tracked <div> closes at its own end tag.
  const nested = [
    ...script,
    '<div>',
    open + '<List let:resolve>\n<div>\n</div>\n' + child + '\n</List>\n' + close,
    '</div>',
  ].join('\n');
  assert.deepEqual(
    checkTemplateUrlBindings('OverflowEndTag.svelte', nested).map(({ line }) => line),
    [nested.split('\n').indexOf(child) + 1],
  );
});

test('deeply nested Svelte block directives do not suppress template findings', () => {
  const depthBeyondLimit = 505;
  const open = '{#if cond}\n'.repeat(depthBeyondLimit);
  const close = '{/if}\n'.repeat(depthBeyondLimit);
  const svelte = `${open}<img src="/hero.png" />\n<a href={profile.website}>Link</a>\n${close}`;
  const a11y = analyzeTemplateFile('DeepBlocks.svelte', svelte);
  assert.equal(a11y.skipReason, undefined);
  assert.ok(a11y.findings.some((item) => item.line === depthBeyondLimit + 1));

  const skipped: string[] = [];
  const urlFindings = checkTemplateUrlBindings('DeepBlocks.svelte', svelte, (reason) => skipped.push(reason));
  assert.deepEqual(skipped, []);
  assert.deepEqual(
    urlFindings.map(({ line }) => line),
    [depthBeyondLimit + 2],
  );
});

test('a Svelte overflow {@const} binding stops shadowing when the region closes', () => {
  const depthBeyondLimit = 505;
  const open = '{#if cond}\n'.repeat(depthBeyondLimit);
  const close = '{/if}\n'.repeat(depthBeyondLimit);
  const inside = '<a href={resolve(profile.website)}>Const shadowed</a>';
  const svelte = [
    '<script>',
    "  import { resolve } from '$app/paths';",
    '</script>',
    open + '{@const resolve = customResolve}\n' + inside + '\n' + close,
    "<a href={resolve('/help')}>Unshadowed after the region</a>",
  ].join('\n');
  const urlFindings = checkTemplateUrlBindings('OverflowConst.svelte', svelte);
  assert.deepEqual(
    urlFindings.map(({ line }) => line),
    [svelte.split('\n').indexOf(inside) + 1],
  );
});

test('Svelte sibling elements share immutable scope snapshots that replace on binding changes', () => {
  const doc = templateDocument(
    'SharedScopes.svelte',
    [
      '{#if ready}',
      '  {@const first = 1}',
      '  <a href={first}>One</a>',
      '  <a href={first}>Two</a>',
      '  {@const second = 2}',
      '  <a href={second}>Three</a>',
      '{/if}',
      '<a href="/home">Outside</a>',
    ].join('\n'),
    'svelte',
  );
  assert.equal(doc.roots.length, 4);
  const [one, two, three, outside] = doc.roots;
  assert.ok(one.scopedNames);
  assert.equal(one.scopedNames, two.scopedNames);
  assert.deepEqual([...one.scopedNames], ['first']);
  assert.ok(three.scopedNames);
  assert.notEqual(three.scopedNames, one.scopedNames);
  assert.deepEqual([...three.scopedNames], ['first', 'second']);
  assert.deepEqual([...one.scopedNames], ['first']);
  assert.equal(outside.scopedNames, undefined);
});
