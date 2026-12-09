import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { decodeSvelteAttributePrefix } from '../../lib/accessibility/template-binding-scope.js';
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
