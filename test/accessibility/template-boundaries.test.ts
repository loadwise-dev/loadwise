import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import {
  hasFrontendSources,
  mayHavePerfMarkup,
  withFrontendListings,
} from '../../lib/accessibility/frontend-detect.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import { analyzeTemplateFile, readVueTemplate } from '../../lib/accessibility/template-file.js';
import { svelteBraceEnd } from '../../lib/accessibility/template-braces.js';
import { buildFix, createFileCache, loadBuilders } from '../../lib/performance/site-fix.js';
import { checkComponentMarkup } from '../../lib/security/files/component-markup.js';
import { tempDirectory } from '../shared/temp-project.js';

function rules(file: string, text: string) {
  const result = analyzeTemplateFile(file, text);
  assert.equal(result.skipReason, undefined);
  return result.findings.map(({ ruleId }) => ruleId);
}

test('the button fix preserves a double-quoted Angular template literal', async (context) => {
  const directory = tempDirectory(context, 'angular-button-');
  const file = path.join(directory, 'card.ts');
  const text = `@Component({template: "<form><button (click)='save()'>Save</button></form>"}) class Card {}`;
  fs.writeFileSync(file, text);
  const finding = {
    file,
    line: 1,
    column: text.indexOf('<button') + 1,
    ruleId: 'a11y-button-missing-type',
    message: '',
  };
  await loadBuilders();
  const fix = buildFix(finding, createFileCache(), { comments: false });
  assert.ok(fix?.requiresReview);
  assert.equal(fix.changes[0].after, text.replace('<button', "<button type='button'"));
});

test('nested object and quoted delimiters stay inside Vue and Angular interpolations', () => {
  for (const expression of ['format({a: {b: 1}})', 'format("}} <img>")']) {
    const interpolation = `{{ ${expression} }}`;
    const markup = `@if (ready) { ${interpolation}<span></span> }<div></div>`;
    const { roots } = templateDocument('card.component.html', markup, 'angular');
    assert.deepEqual(
      roots.map(({ tagName, isConditional }) => [tagName, isConditional]),
      [
        ['span', true],
        ['div', undefined],
      ],
    );
    assert.deepEqual(rules('Page.vue', `<template>${interpolation}<img alt="ok"></template>`), []);
  }
});

test('Svelte attribute interpolations can use the outer quote and a comparison', () => {
  const expression = '"{count("a") > 0 ? "Yes" : "No"}"';
  const { roots } = templateDocument('Page.svelte', `<img title=${expression} alt="Logo" />`, 'svelte');
  assert.deepEqual(
    roots[0].attributes.map(({ name }) => name),
    ['title', 'alt'],
  );
  assert.deepEqual(rules('Page.svelte', `<img data-note=${expression} alt="Logo" />`), []);
  assert.deepEqual(rules('Page.svelte', `<img data-note=${expression} />`), ['a11y-img-missing-alt']);
});

test('Astro shorthand is a named binding and columns use UTF-16 after non-ASCII text', () => {
  const text = 'Café 😀<img {src} /><img { alt } /><img {...props} />';
  assert.deepEqual(
    analyzeTemplateFile('Page.astro', text).findings.map(({ ruleId, column }) => [ruleId, column]),
    [['a11y-img-missing-alt', text.indexOf('<img') + 1]],
  );
});

test('Astro component names that resemble HTML remain opaque while native shorthand stays analyzable', () => {
  const source = '<HTML><img /></HTML><IMG /><img {src} />';
  assert.deepEqual(
    analyzeTemplateFile('Page.astro', source).findings.map(({ ruleId, column }) => [ruleId, column]),
    [['a11y-img-missing-alt', source.lastIndexOf('<img') + 1]],
  );
});

test('Angular normalizes tag boundaries and keeps void elements separate from their siblings', () => {
  const source = '<DIV><IMG><INPUT aria-label="Name"><span>Label</SPAN></div><P>Next</P>';
  const { roots } = templateDocument('page.component.html', source, 'angular');
  assert.deepEqual(
    roots.map(({ tagName }) => tagName),
    ['div', 'p'],
  );
  assert.deepEqual(
    roots[0].children.map(({ tagName }) => tagName),
    ['img', 'input', 'span'],
  );
  assert.deepEqual(rules('page.component.html', source), ['a11y-img-missing-alt']);
});

test('mixed-case Vue template wrappers stay transparent without changing inner component names', () => {
  const source = '<TEMPLATE><Button/><img></Template><style>button{}</style>';
  const document = readVueTemplate('Card.vue', source);
  assert.deepEqual(
    document?.roots.map(({ tagName, isIntrinsic }) => [tagName, isIntrinsic]),
    [
      ['Button', false],
      ['img', true],
    ],
  );
  assert.equal(document?.componentStyles, true);
});

test('Alpine state and transition directives do not name an icon button', () => {
  const button = (attributes: string) =>
    rules('page.html', `<button ${attributes}><svg aria-hidden="true"></svg></button>`);
  for (const directive of ['x-data="{}"', 'x-transition', 'x-transition:enter.duration.500ms', 'x-ref="icon"'])
    assert.deepEqual(button(directive), ['a11y-button-missing-name'], directive);
  for (const directive of ['x-text="name"', 'x-html="content"', 'x-bind:aria-label="name"', 'v-t="name"'])
    assert.deepEqual(button(directive), [], directive);
});

test('Astro distinguishes empty SVG titles from dynamic and nonempty titles', () => {
  const svg = (title: string) => rules('Page.astro', `<svg role="img"><title>${title}</title></svg>`);
  assert.deepEqual(svg('  '), ['a11y-svg-image-missing-name']);
  assert.deepEqual(svg('{title}'), []);
  assert.deepEqual(svg('Logo'), []);
});

test('abruptly closed HTML comments do not mask markup or Vue blocks', () => {
  for (const comment of ['<!-->', '<!--->', '<!-- <img> -->']) {
    assert.deepEqual(rules('page.html', `${comment}<img>`), ['a11y-img-missing-alt']);
    assert.deepEqual(rules('Page.vue', `${comment}<template><img></template>`), ['a11y-img-missing-alt']);
  }
});

test('Jinja set block filter keyword arguments do not declare an inline assignment', () => {
  const block = "{% set label | replace(old='a', new='b') %}<img>{% endset %}";
  const inline = "{% set label = name | replace(old='a', new='b') %}";
  assert.deepEqual(rules('page.html.j2', block + inline + '<img>'), ['a11y-img-missing-alt']);
});

test('a Svelte attachment may supply a name but does not hide unrelated missing attributes', () => {
  const button = (attributes: string) =>
    rules('Page.svelte', `<button ${attributes}><svg aria-hidden="true"/></button>`);
  assert.deepEqual(button(''), ['a11y-button-missing-name']);
  assert.deepEqual(button('{@attach fillLabel}'), []);
  assert.deepEqual(rules('Page.svelte', '<img {@attach action} />'), ['a11y-img-missing-alt']);
});

test('stopping propagation does not prevent a button submitting a form', () => {
  for (const [file, handler] of [
    ['Page.vue', '@click.stop'],
    ['card.component.html', '(click)="$event.stopPropagation()"'],
    ['Page.svelte', 'on:click={(event) => event.stopPropagation()}'],
  ]) {
    const markup = `<form><button ${handler}>Save</button><div ${handler}>Panel</div></form>`;
    assert.deepEqual(rules(file, file.endsWith('.vue') ? `<template>${markup}</template>` : markup), [
      'a11y-button-missing-type',
    ]);
  }
});

test('frontend detection does not retain listings across scans', (context) => {
  const directory = tempDirectory(context, 'frontend-rescan-');
  withFrontendListings(() => {
    assert.equal(hasFrontendSources(directory), false);
    fs.writeFileSync(path.join(directory, 'Page.vue'), '<template><img></template>');
    assert.equal(mayHavePerfMarkup(directory), false);
  });
  withFrontendListings(() => {
    assert.equal(hasFrontendSources(directory), true);
    assert.equal(mayHavePerfMarkup(directory), true);
  });
});

test('dynamic self-closing tags leave siblings visible and raw HTML closers ignore case', () => {
  assert.deepEqual(rules('page.html', '<{Icon} /><img></{Wrapper}>'), ['a11y-img-missing-alt']);
  for (const close of ['SCRIPT', 'Style', 'TEXTAREA', 'Title']) {
    const text = `<{{ tag }}>const markup = '<img>';</${close}><img>`;
    assert.deepEqual(
      analyzeTemplateFile('page.html.j2', text).findings.map(({ column }) => column),
      [text.lastIndexOf('<img>') + 1],
    );
  }
});

test('Svelte directive leading whitespace preserves block scope, locations and HTML bindings', () => {
  const text = '{ #each items as item }<span>{ @html item }</span>{ /each }<div></div>';
  const { roots } = templateDocument('Card.svelte', text, 'svelte');
  assert.equal(roots[0].isConditional, true);
  assert.ok(roots[0].scopedNames?.has('item'));
  assert.equal(roots[1].isConditional, undefined);
  assert.equal(roots[1].scopedNames, undefined);
  assert.deepEqual(
    checkComponentMarkup('Card.svelte', text).findings.map(({ column }) => column),
    [text.indexOf('{ @html') + 1],
  );
});

test('Svelte regex braces after conditional, unary and arrow operators stay inside the expression', () => {
  for (const source of [
    '{cond ? /}/ : /a/}',
    '{cond ? /a/ : /}/}',
    '{!/}/.test(text)}',
    '{~/}/.test(text)}',
    '{text => /}/.test(text)}',
  ])
    assert.equal(svelteBraceEnd(source, 0), source.length - 1, source);
});

test('Angular block conditions balance parentheses around regex and nested template literals', () => {
  for (const block of ['@if (/[)]/.test(name))', '@if (`hi ${`)`}`)', '@for (item of filter(/[)]/); track item.id)']) {
    const { roots } = templateDocument('card.component.html', `${block} { <span></span> }<div></div>`, 'angular');
    assert.equal(roots[0].isConditional, true, block);
    assert.equal(roots[1].isConditional, undefined, block);
  }
});

test('two-way Angular properties are bindings while ngModel does not supply arbitrary attributes', () => {
  assert.deepEqual(rules('card.component.html', '<img [(alt)]="description">'), []);
  assert.deepEqual(rules('card.component.html', '<img [(ngModel)]="source">'), ['a11y-img-missing-alt']);
  const { roots } = templateDocument('card.component.html', '<input [(value)]="email">', 'angular');
  assert.equal(roots[0].attributes[0].twoWayBinding, true);
});

test('Jinja processes template directives even in script and style bodies', () => {
  for (const tag of ['script', 'style']) {
    const complete = `<${tag}>{% if enabled %}{{ content }}{% endif %}</${tag}><img>`;
    assert.deepEqual(rules('page.html.j2', complete), ['a11y-img-missing-alt']);
    assert.match(analyzeTemplateFile('page.html.j2', complete.replace('{% endif %}', '')).skipReason ?? '', /unclosed/);
  }
});
