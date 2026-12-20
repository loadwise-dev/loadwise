// Markup templates (.html, .vue, .svelte, inline Angular) read into the accessibility element model.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import { inlineAngularTemplates } from '../../lib/accessibility/angular-inline.js';
import { walkElements } from '../../lib/accessibility/markup.js';
import type { MarkupAttribute, MarkupDocument, MarkupElement } from '../../lib/accessibility/markup.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import type { TemplateDialect } from '../../lib/accessibility/template-elements.js';
import { checkTemplateFile } from './check-template-file.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/accessibility/analyze.js';

function parse(text: string, dialect: TemplateDialect = 'html'): MarkupDocument {
  return templateDocument('sample', text, dialect);
}

function elements(document: MarkupDocument): MarkupElement[] {
  return [...walkElements(document.roots)];
}

function only(text: string, dialect: TemplateDialect = 'html'): MarkupElement {
  const [first] = parse(text, dialect).roots;
  assert.ok(first, `no element parsed from ${text}`);
  return first;
}

function attributeSummary(attributes: readonly MarkupAttribute[]): string[] {
  return attributes.map((attribute) =>
    attribute.value.kind === 'static' ? `${attribute.name}=${attribute.value.text}` : `${attribute.name}=<dynamic>`,
  );
}

function tagNames(document: MarkupDocument): string[] {
  return elements(document).map((element) => element.tagName);
}

test('iframe fallback children are outside the rendered document Tab order', () => {
  for (const [tag, expected] of [
    ['iframe', []],
    ['div', [[2, 3]]],
  ] as const) {
    const markup = `<${tag} title="Preview" aria-hidden="true">\n  <button>Save</button></${tag}>`;
    const findings = checkMarkup(parse(markup)).filter(({ ruleId }) => ruleId === 'a11y-aria-hidden-focus');
    assert.deepEqual(
      findings.map(({ line, column }) => [line, column]),
      expected,
    );
  }
});

test('Vue and Alpine visibility directives distinguish possibly hidden Tab stops from rendered controls', () => {
  const rule = 'a11y-aria-hidden-focus';
  for (const [dialect, directive, exposed] of [
    ['vue', 'v-show="false"', false],
    ['vue', 'v-show="visible"', false],
    ['vue', 'v-show="true"', true],
    ['vue', 'v-if="visible"', true],
    ['vue', '', true],
    ['html', 'x-show.important="false"', false],
    ['html', 'x-show.important="true"', true],
  ] as const) {
    for (const [source, location] of [
      [`<div ${directive} aria-hidden="true" tabindex="0">Widget</div>`, [1, 1]],
      [`<div ${directive} aria-hidden="true">\n  <button>Save</button></div>`, [2, 3]],
    ] as const) {
      const findings = checkMarkup(parse(source, dialect)).filter(({ ruleId }) => ruleId === rule);
      assert.deepEqual(
        findings.map(({ line, column }) => [line, column]),
        exposed ? [location] : [],
        source,
      );
    }
  }
});

test('comments, doctype and CDATA hold no elements', () => {
  const document = parse('<!doctype html><!-- <img src=x> --><![CDATA[ <b> ]]><p>a</p>');
  assert.deepEqual(tagNames(document), ['p']);
});

test('script and style bodies are not parsed as markup', () => {
  const document = parse('<script>var s = "<img src=x>"; if (a < b) {}</script><style>a > b {}</style><p>x</p>');
  assert.deepEqual(tagNames(document), ['script', 'style', 'p']);
  assert.equal(elements(document)[0]?.children.length, 0);
});

test('a > inside a quoted attribute value does not end the tag', () => {
  const element = only('<a title="a > b" href=\'x>y\'>go</a>');
  assert.deepEqual(attributeSummary(element.attributes), ['title=a > b', 'href=x>y']);
});

test('unquoted and valueless attributes', () => {
  const element = only('<input type=text disabled value=a/b>');
  assert.deepEqual(attributeSummary(element.attributes), ['type=text', 'disabled=', 'value=a/b']);
});

test('void elements and self-closing tags take no children', () => {
  const document = parse('<div><img src="a"><br><input>text<Foo/><hr/></div>', 'vue');
  const [div] = document.roots;
  assert.deepEqual(
    div?.children.map((child) => child.tagName),
    ['img', 'br', 'input', 'Foo', 'hr'],
  );
});

test('standalone HTML keeps non-void tags open and preserves foreign self-closing tags', () => {
  const { children } = only('<main><input/><div/><p>Nested</p></div><svg><g/><rect/></svg></main>', 'html');
  assert.deepEqual(
    children.map(({ tagName }) => tagName),
    ['input', 'div', 'svg'],
  );
  assert.deepEqual(
    children[1].children.map(({ tagName }) => tagName),
    ['p'],
  );
  assert.deepEqual(
    children[2].children.map(({ tagName }) => tagName),
    ['g', 'rect'],
  );

  for (const dialect of ['vue', 'svelte', 'angular'] as const) {
    assert.deepEqual(
      only('<main><div/><p>Sibling</p></main>', dialect).children.map(({ tagName }) => tagName),
      ['div', 'p'],
    );
  }
});

test('a new HTML button closes the previous button through inline descendants', () => {
  for (const nested of ['', '<span>']) {
    const source = `<main><button type="button" aria-hidden="true" tabindex="-1"/>${nested}<button type="button">Save</button></main>`;
    const { children } = only(source, 'html');
    assert.deepEqual(
      children.map(({ tagName }) => tagName),
      ['button', 'button'],
    );
    assert.deepEqual(
      checkTemplateFile('page.html', source).filter(({ ruleId }) => ruleId === 'a11y-aria-hidden-focus'),
      [],
    );
  }
  const scoped = only('<button><template><button>Template</button></template></button>', 'html');
  assert.deepEqual(
    scoped.children.map(({ tagName }) => tagName),
    ['template'],
  );
});

test('obsolete HTML param remains void with or without a self-closing slash', () => {
  for (const slash of ['', '/']) {
    const source = `<main><param aria-hidden="true"${slash}><button type="button">Save</button></main>`;
    const { children } = only(source, 'html');
    assert.deepEqual(
      children.map(({ tagName }) => tagName),
      ['param', 'button'],
    );
    assert.deepEqual(
      checkTemplateFile('page.html', source).filter(({ ruleId }) => ruleId === 'a11y-aria-hidden-focus'),
      [],
    );
  }
});

test('unclosed elements close at the end and unmatched end tags are ignored', () => {
  const document = parse('</span><div><p>one<span>two</div></b><p>three');
  assert.deepEqual(tagNames(document), ['div', 'p', 'span', 'p']);
  assert.equal(document.roots.length, 2);
});

test('HTML tag names are case-insensitive', () => {
  const element = only('<IMG SRC="a.png" ALT="x">');
  assert.equal(element.tagName, 'img');
  assert.equal(element.isIntrinsic, true);
  assert.deepEqual(attributeSummary(element.attributes), ['src=a.png', 'alt=x']);
});

test('list items and table cells close implicitly in HTML', () => {
  const document = parse('<ul><li>a<li>b</ul><table><tr><td>1<td>2<tr><td>3</table>');
  const [list, table] = document.roots;
  assert.equal(list?.children.length, 2);
  assert.equal(table?.children.length, 2);
  assert.equal(table?.children[0]?.children.length, 2);
});

test('title and textarea bodies are raw text', () => {
  const document = parse('<title>a <b> c</title><textarea><i></textarea>');
  assert.deepEqual(tagNames(document), ['title', 'textarea']);
});

test('Vue click.capture keeps the capture phase on the click attribute', () => {
  for (const source of ['<div @click.capture="track">x</div>', '<div v-on:click.capture="track">x</div>']) {
    const click = only(source, 'vue').attributes.find(({ name }) => name === 'onclick');
    assert.equal(click?.capturePhase, true, source);
  }
  assert.equal(
    only('<div @click="track">x</div>', 'vue').attributes.find(({ name }) => name === 'onclick')?.capturePhase,
    undefined,
  );
  const capturePrevent = only('<div @click.capture.prevent="track">x</div>', 'vue').attributes.find(
    ({ name }) => name === 'onclick',
  );
  assert.equal(capturePrevent?.capturePhase, true);
  assert.equal(capturePrevent?.preventsDefault, true);
  const guardedPrevent = only('<div @click.ctrl.capture.prevent="track">x</div>', 'vue').attributes.find(
    ({ name }) => name === 'onclick',
  );
  assert.equal(guardedPrevent?.capturePhase, true);
  assert.equal(guardedPrevent?.preventsDefault, undefined);
});

test('Vue attribute bindings are unwrapped', () => {
  const element = only(
    '<img :alt="a" v-bind:src="b" @click.prevent="f" v-on:keydown.enter="g" v-model="m" v-if="x" class="c" #default>',
    'vue',
  );
  assert.deepEqual(attributeSummary(element.attributes), [
    'alt=<dynamic>',
    'src=<dynamic>',
    'onclick=<dynamic>',
    'onkeydown=<dynamic>',
    'value=<dynamic>',
    'class=c',
  ]);
  assert.equal(element.hasSpreadAttributes, false);
});

test('Vue v-bind object and dynamic argument are spreads; interpolated values are dynamic', () => {
  assert.equal(only('<img v-bind="props">', 'vue').hasSpreadAttributes, true);
  assert.equal(only('<img :[name]="x">', 'vue').hasSpreadAttributes, true);
  assert.deepEqual(attributeSummary(only('<img alt="{{ x }}">', 'vue').attributes), ['alt=<dynamic>']);
});

test('Angular property bindings keep a non-ARIA aria-prefixed input name out of the aria- check', () => {
  const element = only('<a [ariaCurrentWhenActive]="mode" [ariaLabel]="label"></a>', 'angular');
  assert.deepEqual(attributeSummary(element.attributes), ['ariacurrentwhenactive=<dynamic>', 'aria-label=<dynamic>']);
});

test('an empty handler registers no click handler', () => {
  for (const [dialect, source] of [
    ['vue', '<div @click="() => {}">x</div>'],
    ['angular', '<div (click)="{}">x</div>'],
    ['svelte', '<div on:click={() => {}}>x</div>'],
  ] as const) {
    assert.deepEqual(attributeSummary(only(source, dialect).attributes), [], dialect);
  }
});

test('Angular bindings are unwrapped and structural directives ignored', () => {
  const element = only(
    '<img [alt]="a" [attr.aria-label]="b" (click)="f()" (keydown.enter)="g()" [(ngModel)]="m" *ngIf="x" #ref [class.on]="y" [ariaLabel]="z" alt2="{{ q }}">',
    'angular',
  );
  assert.deepEqual(attributeSummary(element.attributes), [
    'alt=<dynamic>',
    'aria-label=<dynamic>',
    'onclick=<dynamic>',
    'onkeydown=<dynamic>',
    'aria-label=<dynamic>',
    'alt2=<dynamic>',
  ]);
});

test('Svelte bindings, spreads and blocks', () => {
  const element = only(
    '<img alt={a} {src} {...props} on:click|preventDefault={f} bind:value class:on={x} use:tip bind:this={el} title="plain">',
    'svelte',
  );
  assert.deepEqual(attributeSummary(element.attributes), [
    'alt=<dynamic>',
    'src=<dynamic>',
    'onclick=<dynamic>',
    'value=<dynamic>',
    // An action can set the element's text or attributes, so it stays as a dynamic attribute.
    'use:tip=<dynamic>',
    'title=plain',
  ]);
  assert.equal(element.hasSpreadAttributes, true);
  const block = only('<ul>{#each items as item}<li>{item}</li>{/each}</ul>', 'svelte');
  assert.equal(block.children.length, 1);
  assert.equal(only('<div>{#if a < b}<img src="x">{/if}</div>', 'svelte').children.length, 1);
  assert.equal(only('<img {...$$restProps}>', 'svelte').hasSpreadAttributes, true);
});

test('framework bindings inside a plain HTML file are understood', () => {
  const element = only('<img :alt="a" x-bind:src="b" [title]="c" @click="d">');
  assert.deepEqual(attributeSummary(element.attributes), [
    'alt=<dynamic>',
    'src=<dynamic>',
    'title=<dynamic>',
    'onclick=<dynamic>',
  ]);
});

test('components are not intrinsic', () => {
  assert.equal(only('<Button/>', 'vue').isIntrinsic, false);
  assert.equal(only('<button/>', 'vue').isIntrinsic, true);
  assert.equal(only('<app-root></app-root>', 'angular').isIntrinsic, false);
  assert.equal(only('<Foo.Bar/>', 'svelte').isIntrinsic, false);
  assert.equal(only('<svelte:head></svelte:head>', 'svelte').isIntrinsic, false);
});

test('template and ng-container wrappers are transparent', () => {
  const vue = only('<div><template v-if="a"><img src="x"><template #foo>hi</template></template></div>', 'vue');
  assert.deepEqual(
    vue.children.map((child) => child.tagName),
    ['img'],
  );
  const angular = only(
    '<ul><ng-container *ngIf="a"><li>x</li></ng-container><ng-template #t><li>y</li></ng-template></ul>',
    'angular',
  );
  assert.equal(angular.children.length, 2);
  const html = only('<template><p>x</p></template>');
  assert.equal(html.tagName, 'template');
});

test('server template constructs: attributes and text are treated as unknown, not as missing', () => {
  const dynamic = only('<img src="{{ url }}" alt="<%= alt %>" {% if a %}class="x"{% endif %}>');
  assert.deepEqual(attributeSummary(dynamic.attributes), ['src=<dynamic>', 'alt=<dynamic>', 'class=x']);
  assert.equal(dynamic.hasSpreadAttributes, true);
  assert.equal(only('<div>{% if a < b %}<img src="x">{% endif %}</div>').children.length, 1);
});

test('positions are 1-based lines and columns of the whole text', () => {
  const text = 'line one\n  <div\n    class="a">\n    <img src="x"></div>';
  const document = parse(text);
  const div = document.roots[0];
  const image = div?.children[0];
  assert.equal(div?.line, 2);
  assert.equal(div?.column, 3);
  assert.equal(div?.attributes[0]?.line, 3);
  assert.equal(div?.attributes[0]?.column, 5);
  assert.equal(image?.line, 4);
  assert.equal(image?.column, 5);
  assert.equal(document.text, text);
});

function missingAltFindings(file: string, text: string) {
  return checkTemplateFile(file, text).filter((finding) => finding.ruleId === 'a11y-img-missing-alt');
}

test('a vue template block keeps positions relative to the whole file', () => {
  const text = '<script>x</script>\n<template>\n  <img src="a">\n</template>';
  const findings = missingAltFindings('Sample.vue', text);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 3);
  assert.equal(findings[0].column, 3);
});

test('vue template region handles nesting, other blocks and pug', () => {
  const nested = '<style>p {}</style>\n<template><template v-if="a"><img src="a"></template><p>y</p></template>';
  assert.deepEqual(
    missingAltFindings('Nested.vue', nested).map((finding) => finding.line),
    [2],
  );
  assert.deepEqual(missingAltFindings('Pug.vue', '<template lang="pug">\nimg(src="a")\n</template>'), []);
  const dataLang = '<template data-lang="pug" lang="html"><img src="a"></template>';
  assert.equal(missingAltFindings('DataLang.vue', dataLang).length, 1);
  const quotedLang = '<template title=\'lang="pug"\'><img src="a"></template>';
  assert.equal(missingAltFindings('QuotedLang.vue', quotedLang).length, 1);
  const withI18n = '<i18n>{"a": "<template>"}</i18n>\n<template><img src="a"></template>';
  assert.equal(missingAltFindings('Blocks.vue', withI18n).length, 1);
  assert.deepEqual(missingAltFindings('NoTemplate.vue', '<script><img src="a"></script>'), []);
});

test('inline Angular templates point into the .ts file', () => {
  const source = [
    "import { Component } from '@angular/core';",
    '@Component({',
    "  selector: 'app-x',",
    '  template: `',
    '    <img src="a.png">',
    '  `,',
    '})',
    'export class X {}',
    "@Component({ template: '<button>{{ a }}</button>' })",
    'export class Y {}',
    '@Component({ template: `<p>${dynamic}</p>` })',
    'export class Z {}',
    '@Other({ template: "<b></b>" })',
    'export class W {}',
  ].join('\n');
  const documents = withProgram(source, {}, (program, sourceFile) =>
    inlineAngularTemplates(sourceFile, 'x.component.ts', program.getTypeChecker()),
  );
  assert.equal(documents.length, 2);
  const image = documents[0]?.roots[0];
  assert.equal(image?.tagName, 'img');
  assert.equal(image?.line, 5);
  assert.equal(image?.column, 5);
  assert.equal(documents[0]?.text, source);
  const button = documents[1]?.roots[0];
  assert.equal(button?.line, 9);
});

test('checkTemplateFile reads markup files and skips others', () => {
  const findings = checkTemplateFile('page.html', '<html>\n<body>\n<img src="a.png">\n</body></html>');
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['a11y-html-missing-lang', 1],
      ['a11y-img-missing-alt', 3],
    ],
  );
  assert.deepEqual(checkTemplateFile('notes.txt', '<img src="a.png">'), []);
  assert.deepEqual(checkTemplateFile('vendor/page.html', '<img src="a.png">'), []);
  assert.deepEqual(checkTemplateFile('page.min.html', '<img src="a.png">'), []);
  assert.deepEqual(checkTemplateFile('page.html', '<!-- Generated by tool. Do not edit. -->\n<img src="a.png">'), []);
  assert.deepEqual(checkTemplateFile('Page.vue', '<template lang="pug">\nimg(src="a")\n</template>'), []);
});

test('scanMarkupFiles records oversized Astro and plain HTML source as skipped coverage', async (context) => {
  const { scanMarkupFiles } = await import('../../lib/accessibility/markup-files.js');
  const directory = tempDirectory(context, 'loadwise-a11y-astro-size-');
  const ordinary = path.join(directory, 'Ordinary.astro');
  const oversized = path.join(directory, 'Oversized.ASTRO');
  const html = path.join(directory, 'Large.html');
  for (const file of [ordinary, oversized, html]) fs.writeFileSync(file, '<img src="picture.png">\n');
  for (const file of [oversized, html]) fs.truncateSync(file, (1 << 20) + 1);

  const result = scanMarkupFiles({ roots: [], explicitFiles: [ordinary, oversized, html] });
  assert.equal(result.scannedFiles, 1);
  assert.deepEqual(
    result.findings.map(({ ruleId }) => ruleId),
    ['a11y-img-missing-alt'],
  );
  assert.equal(result.skippedFiles?.length, 2);
  assert.match(result.skippedFiles?.[0].file ?? '', /Oversized\.ASTRO$/);
  assert.match(result.skippedFiles?.[0].reason ?? '', /Astro source exceeds the 1 MiB size limit/);
  assert.match(result.skippedFiles?.[1].file ?? '', /Large\.html$/);
  assert.match(result.skippedFiles?.[1].reason ?? '', /HTML source exceeds the 1 MiB size limit/);
});

test('scanMarkupFiles reports unsupported Vue template preprocessors as skipped coverage while keeping script-only SFCs', async (context) => {
  const { scanMarkupFiles } = await import('../../lib/accessibility/markup-files.js');
  const os = await import('node:os');
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-vue-pug-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const pugVue = path.join(root, 'PugCard.vue');
  const scriptOnlyVue = path.join(root, 'ScriptOnly.vue');
  const htmlVue = path.join(root, 'HtmlCard.vue');
  fs.writeFileSync(pugVue, '<template lang="pug">\nimg(src="a")\n</template>\n');
  fs.writeFileSync(scriptOnlyVue, '<script setup lang="ts">\nexport const x = 1;\n</script>\n');
  fs.writeFileSync(htmlVue, '<template>\n  <img src="a.png">\n</template>\n');

  const pugScan = scanMarkupFiles({ roots: [], explicitFiles: [pugVue] });
  assert.equal(pugScan.scannedFiles, 0);
  assert.equal(pugScan.skippedFiles?.length, 1);
  assert.match(pugScan.skippedFiles?.[0].reason ?? '', /lang="pug"/);

  const longLineVue = path.join(root, 'LongPug.vue');
  fs.writeFileSync(
    longLineVue,
    `<template lang="pug">
${'p '.repeat(3000)}
</template>
`,
  );
  const longLineScan = scanMarkupFiles({ roots: [], explicitFiles: [longLineVue] });
  assert.match(longLineScan.skippedFiles?.[0].reason ?? '', /lang="pug"/);

  const scriptScan = scanMarkupFiles({ roots: [], explicitFiles: [scriptOnlyVue] });
  assert.equal(scriptScan.scannedFiles, 1);
  assert.equal(scriptScan.skippedFiles, undefined);

  const htmlScan = scanMarkupFiles({ roots: [], explicitFiles: [htmlVue] });
  assert.equal(htmlScan.scannedFiles, 1);
  assert.equal(htmlScan.skippedFiles, undefined);
  assert.ok(htmlScan.findings.some((f) => f.ruleId === 'a11y-img-missing-alt'));
});

test('Angular component styles can override inline hiding in both template forms', (context) => {
  const directory = tempDirectory(context, 'loadwise-a11y-');
  const markup = '<div style="display:none"><input></div>';
  fs.writeFileSync(
    path.join(directory, 'card.ts'),
    "@Component({ templateUrl: './card.html', styleUrl: './card.css' }) class Card {}",
  );
  const external = checkTemplateFile(path.join(directory, 'card.html'), markup);
  const inline = withProgram(
    `import { Component } from '@angular/core'; @Component({ template: '${markup}', styleUrls: ['./card.css'] }) class Card {}`,
    {},
    analyzeFile,
  );
  for (const findings of [external, inline])
    assert.deepEqual(
      findings.map(({ ruleId }) => ruleId),
      ['a11y-missing-form-label'],
    );
});

test('empty inline Angular stylesheet metadata cannot override hidden markup', () => {
  for (const styles of ['styles: []', "styles: ['  ']", "styleUrl: ''", 'styleUrls: []']) {
    const findings = withProgram(
      `import { Component } from '@angular/core'; @Component({ template: '<div style="display:none"><input></div>', ${styles} }) class Card {}`,
      {},
      analyzeFile,
    );
    assert.deepEqual(findings, [], styles);
  }
});

test('an html file named by a sibling templateUrl is read as Angular', (context) => {
  const directory = tempDirectory(context, 'loadwise-a11y-');
  fs.writeFileSync(path.join(directory, 'card.ts'), "@Component({ templateUrl: './card.html' }) class Card {}");
  const htmlPath = path.join(directory, 'card.html');
  fs.writeFileSync(htmlPath, '<img [alt]="label" src="a.png">');
  const findings = checkTemplateFile(htmlPath, '<img [alt]="label" src="a.png">');
  assert.equal(findings.filter((finding) => finding.ruleId === 'a11y-img-missing-alt').length, 0);
});

test('click bindings that only stop propagation are not activation handlers', () => {
  const clickableRuleIds = (dialect: TemplateDialect, markup: string): string[] =>
    checkMarkup(templateDocument(`panel.${dialect}`, markup, dialect)).map((finding) => finding.ruleId);
  const silent: [TemplateDialect, string][] = [
    ['vue', '<div @click.stop>x</div>'],
    ['vue', '<div @click="$event.stopPropagation()">x</div>'],
    ['angular', '<div (click)="$event.stopPropagation()">x</div>'],
    ['svelte', '<div on:click={(event) => event.stopPropagation()}>x</div>'],
    ['svelte', '<div on:click={(event) => { event.stopPropagation(); }}>x</div>'],
    ['svelte', '<div onclick={(event) => event.stopPropagation()}>x</div>'],
    ['svelte', '<div onclick={() => {}}>x</div>'],
  ];
  for (const [dialect, markup] of silent) assert.deepEqual(clickableRuleIds(dialect, markup), [], markup);
  const flagged: [TemplateDialect, string][] = [
    ['vue', '<div @click="open">x</div>'],
    ['angular', '<div (click)="open()">x</div>'],
    ['svelte', '<div on:click={open}>x</div>'],
    ['svelte', '<div on:click={(event) => { event.stopPropagation(); update(); }}>x</div>'],
    ['svelte', '<div on:click>x</div>'],
    ['svelte', '<div onclick={open}>x</div>'],
    ['svelte', '<div onclick={(event) => { event.stopPropagation(); update(); }}>x</div>'],
  ];
  for (const [dialect, markup] of flagged) {
    const findings = checkMarkup(templateDocument(`panel.${dialect}`, '\n  ' + markup, dialect));
    assert.deepEqual(
      findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
      [['a11y-clickable-non-interactive', 2, 3]],
      markup,
    );
  }
});

test('Svelte click normalization preserves default form submission and respects undefined bindings', () => {
  const source = [
    '<form>',
    '<button onclick={(event) => event.stopPropagation()}>Submit</button>',
    '<button onclick={(event) => event.preventDefault()}>Cancel</button>',
    '<button type="button" onclick={(event) => event.stopPropagation()}>Close</button>',
    '<div onclick={undefined}>Static</div>',
    '<div onclick={null}>Static</div>',
    '{#each handlers as undefined}<div onclick={undefined}>Interactive</div>{/each}',
    '</form>',
  ].join('\n');
  assert.deepEqual(
    checkTemplateFile('actions.svelte', source).map(({ ruleId, line }) => [ruleId, line]),
    [
      ['a11y-button-missing-type', 2],
      ['a11y-clickable-non-interactive', 7],
    ],
  );
  for (const declaration of ['<script>const undefined = activate;</script>', '{#snippet undefined()}x{/snippet}']) {
    const shadowed = '<div onclick={undefined}>Interactive</div>' + declaration;
    assert.deepEqual(
      checkTemplateFile('actions.svelte', shadowed).map(({ ruleId }) => ruleId),
      ['a11y-clickable-non-interactive'],
      declaration,
    );
  }
});

test('Svelte numeric tabindex preserves proven canvas focus', () => {
  const source = [
    '<section aria-hidden="true">',
    '<canvas tabindex={0}></canvas>',
    '<canvas tabindex={-1}></canvas>',
    '<canvas tabindex={index}></canvas>',
    '<canvas tabindex={0 + index}></canvas>',
    '</section>',
  ].join('\n');
  const findings = checkTemplateFile('charts.svelte', source);
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [['a11y-aria-hidden-focus', 2]],
  );
});

test('Vue balances actual template tags and retains source positions', () => {
  const source = [
    '<template>',
    '  <!-- </template> -->',
    '  <section title="</template>">',
    '    <template v-if="shown"><img src="nested"></template>',
    '    <template v-if="empty" />',
    '    <img src="after">',
    '  </section>',
    '</template>',
    '<custom><img src="outside"></custom>',
  ].join('\n');
  const findings = checkTemplateFile('Card.vue', source).filter(({ ruleId }) => ruleId === 'a11y-img-missing-alt');
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [4, 28],
      [6, 5],
    ],
  );
});

test('analyzer resolves Angular decorator imports and ignores shadowed and unrelated decorators', () => {
  const source = [
    "import { Component as View } from '@angular/core';",
    "import * as ng from '@angular/core';",
    "import { Component } from './foreign';",
    "@View({template: '<img>'}) class First {}",
    "@ng.Component({template: '<img>'}) class Second {}",
    "@Component({template: '<img>'}) class Foreign {}",
    'function local(View: any, ng: any) {',
    "  @View({template: '<img>'}) class Shadow {}",
    "  @ng.Component({template: '<img>'}) class NamespaceShadow {}",
    '}',
  ].join('\n');
  const findings = withProgram(source, {}, analyzeFile);
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
    [
      ['a11y-img-missing-alt', 4, 19],
      ['a11y-img-missing-alt', 5, 27],
    ],
  );
});

test('an Angular template file with an interpolation is checked like the same inline template', () => {
  const markup = [
    '<form>',
    '  <p>Hello {{ name }}</p>',
    '  <input type="text" name="nickname">',
    '  <button (click)="remove()"><i class="fa fa-trash"></i></button>',
    '  <a href="/x"><button type="button">Go</button></a>',
    '</form>',
  ].join('\n');
  const inline = [
    "import { Component } from '@angular/core';",
    `@Component({ template: \`${markup}\` }) class UserComponent {}`,
  ].join('\n');
  const ruleIdsOf = (findings: readonly { ruleId: string }[]) => findings.map(({ ruleId }) => ruleId).sort();
  const fromFile = ruleIdsOf(checkTemplateFile('user.component.html', markup));
  assert.deepEqual(fromFile, ruleIdsOf(withProgram(inline, {}, analyzeFile)));
  assert.ok(
    fromFile.includes('a11y-missing-form-label') && fromFile.includes('a11y-button-missing-name'),
    `${fromFile}`,
  );
  assert.ok(fromFile.includes('a11y-nested-interactive'), `${fromFile}`);
});

test('HTML image-map areas and HTML/Vue custom buttons use native control semantics', () => {
  const markup = '<map name="places"><area shape="rect"><area href="/rooms"><area href="/rooms" alt="Rooms"></map>';
  assert.deepEqual(
    missingAltFindings('map.html', markup).map(({ column }) => column),
    [markup.indexOf('<area href') + 1],
  );
  for (const [file, source] of [
    ['Page.html', '<div role="button" onclick="go()">Open</div><button onclick="go()">Open</button>'],
    [
      'Page.vue',
      '<template><div role="button" tabindex="0" @click="go">Open</div><button @click="go">Open</button></template>',
    ],
  ]) {
    const findings = checkTemplateFile(file, source);
    assert.deepEqual(
      findings.map(({ ruleId, column }) => [ruleId, column]),
      [['a11y-clickable-non-interactive', source.indexOf('<div') + 1]],
    );
  }
});
