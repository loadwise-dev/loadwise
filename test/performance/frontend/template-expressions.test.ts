import assert from 'node:assert/strict';
import { test } from 'node:test';
import { markupReads } from '../../../lib/performance/frontend/seo/component-pages.js';
import { interpolationExpressions } from '../../../lib/performance/frontend/template-tracking.js';

test('template interpolations keep adjacent expressions and stop at an unfinished tail', () => {
  const markup = '{{first}}{{ second\n}}' + '{{'.repeat(10_000);
  assert.deepEqual(interpolationExpressions(markup), ['first', ' second\n']);
});

test('Svelte each headers keep collection and fallback reads separate from local bindings', () => {
  const markup = '{#each rows    as   {title: label} (key)}{label}{:else}{empty}{/each}';
  for (const name of ['rows', 'key', 'empty']) assert.equal(markupReads(markup, 'svelte', name), true, name);
  for (const name of ['label', 'title']) assert.equal(markupReads(markup, 'svelte', name), false, name);
  assert.equal(markupReads('{#each rows}{items}{#each others as items}{items}{/each}', 'svelte', 'items'), true);
});

test('Vue loop aliases with whitespace around the separator keep the source read', () => {
  const markup = '<li v-for="entry    of   entries">{{entry}}</li>';
  assert.equal(markupReads(markup, 'vue', 'entries'), true);
  assert.equal(markupReads(markup, 'vue', 'entry'), false);
});
