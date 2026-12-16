// Rules about link text, autoplay, autocomplete and heading order, in JSX and in markup templates.
import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { jsxDocument } from '../../lib/accessibility/jsx-elements.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import { checkTemplateFile } from './check-template-file.js';

function jsxFindings(jsx: string) {
  const file = 'src/App.tsx';
  const sourceFile = ts.createSourceFile(
    file,
    `const view = (${jsx});`,
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TSX,
  );
  return checkMarkup(jsxDocument(sourceFile, file));
}

function jsxRuleIds(jsx: string): string[] {
  return jsxFindings(jsx).map(({ ruleId }) => ruleId);
}

function templateRuleIds(file: string, text: string): string[] {
  return checkTemplateFile(file, text).map(({ ruleId }) => ruleId);
}

function assertJsx(ruleId: string, flagged: readonly string[], silent: readonly string[]): void {
  for (const sample of flagged) assert.deepEqual(jsxRuleIds(sample), [ruleId], sample);
  for (const sample of silent) assert.deepEqual(jsxRuleIds(sample), [], sample);
}

function assertTemplate(file: string, ruleId: string, flagged: readonly string[], silent: readonly string[]): void {
  for (const sample of flagged) assert.deepEqual(templateRuleIds(file, sample), [ruleId], sample);
  for (const sample of silent) assert.deepEqual(templateRuleIds(file, sample), [], sample);
}

test('link-text-not-descriptive flags generic link text in JSX', () => {
  assertJsx(
    'a11y-link-text-not-descriptive',
    [
      '<a href="/x">Click here</a>',
      '<a href="/x"> read more... </a>',
      '<a href="/x">{"here"}</a>',
      '<a href="/x">More</a>',
      '<a href="/x" aria-label="">Click here</a>',
      '<a href="/x" aria-labelledby=" ">More</a>',
    ],
    [
      '<a href="/x">Learn more</a>',
      '<a href="/x">Pricing</a>',
      '<a href="/x" aria-label="Pricing">here</a>',
      '<a href="/x" aria-labelledby="t">here</a>',
      '<a href="/x" aria-label={label}>here</a>',
      '<a href="/x">{label}</a>',
      '<a href="/x">click here <b>for pricing</b></a>',
      '<a href="/x">here <Icon /></a>',
      '<a href="/x">here<span className="sr-only"> for pricing</span></a>',
      '<a href="/x" {...props}>here</a>',
      '<a href="/x"></a>',
      '<Link href="/x">here</Link>',
      '<a id="top">here</a>',
      '<a href="/x" hidden>here</a>',
      '<div hidden><a href="/x">here</a></div>',
      '<a href="/x">Learn more?</a>',
    ],
  );
  for (const hidden of [
    '<a href="/x" aria-hidden="true">here</a>',
    '<div aria-hidden="true"><a href="/x">here</a></div>',
  ]) {
    assert.deepEqual(jsxRuleIds(hidden), ['a11y-aria-hidden-focus']);
  }
});

test('link-text-not-descriptive flags generic link text in html, Vue, Svelte and Angular', () => {
  assertTemplate(
    'page.html',
    'a11y-link-text-not-descriptive',
    ['<a href="/x">Click here</a>', '<A HREF="/x">Read more</A>', '<a href="/x">Read more?</a>'],
    [
      '<a href="/x">Pricing</a>',
      '<a href="/x" aria-label="Pricing">here</a>',
      '<a href="/x">here {{ name }}</a>',
      '<a href="/x"><span>here</span></a>',
      '<a href="/x">here<span class="visually-hidden"> for pricing</span></a>',
      '<a href="/x" aria-labelledby="title">here</a>',
      '<a href="/x"><!-- note -->here</a>',
    ],
  );
  assert.deepEqual(templateRuleIds('Card.vue', '<template><a href="/x">read more</a></template>'), [
    'a11y-link-text-not-descriptive',
  ]);
  assert.deepEqual(templateRuleIds('Card.vue', '<template><a href="/x" v-text="label">here</a></template>'), []);
  assert.deepEqual(templateRuleIds('Card.vue', '<template><a href="/x" v-html="label">here</a></template>'), []);
  assert.deepEqual(templateRuleIds('card.component.html', '<a routerLink="/x" [innerHTML]="label">here</a>'), []);
  assert.deepEqual(templateRuleIds('card.component.html', '<a routerLink="/x" [textContent]="label">here</a>'), []);
  assert.deepEqual(templateRuleIds('Card.vue', '<template><a :to="route">here</a></template>'), [
    'a11y-link-text-not-descriptive',
  ]);
  assert.deepEqual(templateRuleIds('Card.vue', '<template><a id="x">here</a></template>'), []);
  assert.deepEqual(templateRuleIds('Card.svelte', '<a href="/x">here</a>'), ['a11y-link-text-not-descriptive']);
  assert.deepEqual(templateRuleIds('Card.svelte', '<a href="/x">{label}</a>'), []);
  assert.deepEqual(templateRuleIds('card.component.html', '<a routerLink="/x">click here</a>'), [
    'a11y-link-text-not-descriptive',
  ]);
});

test('media-autoplay flags autoplay without muted', () => {
  assertJsx(
    'a11y-media-autoplay',
    [
      '<video autoPlay src="a.mp4" />',
      '<video autoPlay muted={false} />',
      '<video autoPlay controls={false} />',
      '<audio autoPlay />',
      '<video autoPlay={true} />',
      '<video autoPlay controls hidden />',
    ],
    [
      '<video autoPlay muted />',
      '<video autoPlay controls hidden={false} />',
      '<video autoPlay controls aria-hidden={false} />',
      '<video autoPlay controls />',
      '<video autoPlay muted={isMuted} />',
      '<video src="a.mp4" controls />',
      '<video autoPlay={false} />',
      '<video autoPlay={shouldPlay} />',
      '<Video autoPlay />',
      '<video autoPlay {...props} />',
    ],
  );
  assertTemplate(
    'page.html',
    'a11y-media-autoplay',
    [
      '<video autoplay src="a.mp4"></video>',
      '<audio autoplay></audio>',
      '<video autoplay="false"></video>',
      '<video autoplay controls hidden></video>',
      '<div hidden><video autoplay controls></video></div>',
    ],
    ['<video autoplay muted></video>', '<video controls></video>'],
  );
  assert.deepEqual(templateRuleIds('Hero.vue', '<template><video autoplay loop></video></template>'), [
    'a11y-media-autoplay',
  ]);
  assert.deepEqual(templateRuleIds('Hero.vue', '<template><video autoplay :muted="m"></video></template>'), []);
});

test('input-missing-autocomplete flags personal-data inputs without autocomplete', () => {
  assertJsx(
    'a11y-input-missing-autocomplete',
    [
      '<input type="email" aria-label="Email" />',
      '<input type="tel" aria-label="Phone" />',
      '<input name="email" aria-label="Email" />',
      '<input type="text" id="given-name" aria-label="Name" />',
      '<input name="postal_code" aria-label="Code" />',
      '<input name="postalCode" aria-label="Code" />',
      '<input name="cc-number" aria-label="Card" />',
      '<input name="street-address" aria-label="Street" />',
      '<input type="email" value="" aria-label="Email" />',
      '<input type="email" defaultValue="" aria-label="Email" />',
      '<input name="contact" id="email" aria-label="Email" />',
      '<input name="address-line1" aria-label="Street" />',
      '<input name="firstName" aria-label="First" />',
    ],
    [
      '<input type="email" autoComplete="email" aria-label="Email" />',
      '<input type="email" autoComplete="off" aria-label="Email" />',
      '<input type="email" autoComplete={mode} aria-label="Email" />',
      '<input type="hidden" name="email" />',
      '<input type="checkbox" name="email" aria-label="Email" />',
      '<input type="password" name="email" aria-label="Email" />',
      '<input type={kind} name="email" aria-label="Email" />',
      '<input type="email" readOnly aria-label="Email" />',
      '<input type="email" disabled aria-label="Email" />',
      '<input type="email" value={from} aria-label="Email" />',
      '<input type="email" value="a@b.c" aria-label="Email" />',
      '<input name="name" aria-label="Product" />',
      '<input name="address" aria-label="Address" />',
      '<input name="subject" aria-label="Subject" />',
      '<input name="emailFilter" aria-label="Filter" />',
      '<input type="email" {...props} />',
      '<Input type="email" />',
    ],
  );
  assertTemplate(
    'page.html',
    'a11y-input-missing-autocomplete',
    [
      '<input type="email" aria-label="Email">',
      '<input name="phone" aria-label="Phone">',
      '<input type="tel" name="mobile" aria-label="Mobile">',
    ],
    ['<input type="email" autocomplete="email" aria-label="Email">', '<input name="q" aria-label="Search">'],
  );
});

test('Angular form bindings corroborate personal-data control IDs on text inputs', () => {
  const rule = 'a11y-input-missing-autocomplete';
  const email =
    '<input id="emailControl" [formField]="registerForm.email" type="text" matInput aria-label="Email address field">';
  const file = 'register.component.html';
  const direct = '<input id="emailControl" [formControl]="email" aria-label="Email">';
  for (const input of [
    email,
    direct,
    '<input id="phone-control" [formControl]="account.controls.phone" aria-label="Phone">',
    '<input id="firstNameControl" formControlName="firstName" aria-label="First name">',
  ]) {
    const locations = checkTemplateFile(file, '\n  ' + input).map(({ ruleId, line, column }) => [ruleId, line, column]);
    assert.deepEqual(locations, [[rule, 2, 3]], input);
  }
  assertTemplate(
    file,
    rule,
    [],
    [
      direct.replace('"email"', '"emailFilter"'),
      direct.replace('"email"', '"email()"'),
      direct.replace('"email"', '"controls[email]"'),
      direct.replace('aria-label', 'autocomplete="email" aria-label'),
      email.replace('registerForm.email', 'registerForm.contactFilter'),
      email.replace('registerForm.email', 'chooseField().email'),
      email.replace('emailControl', 'emailFilterControl'),
      email.replace('[formField]="registerForm.email"', ''),
      email.replace('matInput', 'autocomplete="email"'),
      email.replace('matInput', 'disabled'),
      email.replace('matInput', '[value]="existing"'),
      `<form autocomplete="off">${email}</form>`,
    ],
  );
});

test('template forms and empty form references do not disable autocomplete', () => {
  for (const source of [
    '<template><form id="prefs" autocomplete="off"></form></template><form id="prefs"></form><input form="prefs" type="email" aria-label="Email">',
    '<form autocomplete="off"><input form="" type="email" aria-label="Email"></form>',
  ])
    assert.ok(templateRuleIds('page.html', source).includes('a11y-input-missing-autocomplete'));
});

test('message address fields need both a matching participant binding and a matching placeholder', () => {
  for (const [binding, placeholder, contextual] of [
    ['to', 'recipient@example.com (default: SMTP_TO)', true],
    ['message.from', 'sender@example.com', true],
    ['globalTo', 'test@example.com (default: SMTP_TO)', true],
    ['defaultFrom', 'test@example.com (default: SMTP_FROM)', true],
    ['defaultFrom', 'test@example.com (default: SMTP_TO)', false],
    ['email', 'recipient@example.com', false],
    ['message.from', 'your@email.com', false],
    ['sender', 'recipient@example.com', false],
  ] as const) {
    const input = `<input type="email" value={${binding}} onChange={update} placeholder="${placeholder}" />`;
    const result = jsxFindings(input).find(({ ruleId }) => ruleId === 'a11y-input-missing-autocomplete');
    assert.ok(result);
    assert.equal(!!result.contextualReason, contextual, input);
  }
});

test('an apparent submit control is contextual only on a reactive form without a submission handler or action', () => {
  for (const [id, attributes, contextual] of [
    ['submitButton', '[formGroup]="model"', true],
    ['submit-btn', '[formGroup]="model" (ngSubmit)="send()"', false],
    ['submitButton', '[formGroup]="model" onsubmit="send()"', false],
    ['submitButton', '[formGroup]="model" action="/save"', false],
    ['submitButton', '', false],
    ['saveButton', '[formGroup]="model"', false],
  ] as const) {
    const form = `<form ${attributes}><button id="${id}" (click)="save()">Send</button></form>`;
    const result = checkTemplateFile('form.component.html', form).find(
      ({ ruleId }) => ruleId === 'a11y-button-missing-type',
    );
    assert.ok(result);
    assert.equal(!!result.contextualReason, contextual, form);
  }
});

test('Vue wrappers only delegate a focus-only click to a matching keyboard-enabled editor', () => {
  for (const [click, attrs, contextual] of [
    ['textEditor?.focus()', '@keydown.enter="submit"', true],
    ['textEditor.focus()', '', false],
    ['other.focus()', '@keydown.enter="submit"', false],
    ['textEditor.focus(); submit()', '@keydown.enter="submit"', false],
    ['textEditor.focus()', '@keydown.enter="submit" disabled', false],
    ['textEditor.focus()', '@keydown.enter="submit" tabindex="-1"', false],
  ] as const) {
    const source = `<template><div @click="${click}"><Editor ref="text-editor" v-model="body" ${attrs} /></div></template>`;
    const result = checkTemplateFile('editor.vue', source).find(
      ({ ruleId }) => ruleId === 'a11y-clickable-non-interactive',
    );
    assert.ok(result);
    assert.equal(!!result.contextualReason, contextual, source);
  }
});

test('a file picker can use several class tokens unless a matching class conflicts with display:none', () => {
  for (const [classes, css, contextual] of [
    ['btn upload', '.btn { color: red } .upload { display: none }', true],
    ['  upload\tbtn  ', '.upload { display: none }', true],
    ['btn\u00a0upload', '.upload { display: none }', false],
    ['btn uploader', '.upload { display: none }', false],
    ['btn upload', '.upload { display: none } .btn { display: block }', false],
    ['btn upload', '.upload { display: none } .btn { all: unset }', false],
    ['btn upload', '.upload { display: none } .other { display: block }', true],
  ] as const) {
    const source = `<template><input class="${classes}" type="file" ref="picker" /></template><style scoped>${css}</style>`;
    const result = checkTemplateFile('upload.vue', source).find(({ ruleId }) => ruleId === 'a11y-missing-form-label');
    assert.ok(result);
    assert.equal(!!result.contextualReason, contextual, source);
  }
});

test('scoped Vue CSS can identify a hidden file picker without inferring visibility from class names alone', () => {
  for (const [style, attributes, contextual] of [
    ['.toolbar {display:flex;} .chooser { display: none; }', 'type="file" ref="picker"', true],
    ['.chooser {display:none}', 'type="text" ref="picker"', false],
    ['.chooser {display:none}', 'type="file" ref="picker" :style="override"', false],
    ['.chooser {display:none}', 'type="file" ref="picker" :class="extra"', false],
    ['.other {display:none}', 'type="file" ref="picker"', false],
    ['.chooser {display:none} .chooser {display:block}', 'type="file" ref="picker"', false],
    ['@media print {.chooser {display:none}}', 'type="file" ref="picker"', false],
    ['/* .chooser {display:none} */', 'type="file" ref="picker"', false],
  ] as const) {
    const source = `<template><input class="chooser" ${attributes} /></template><style scoped>${style}</style>`;
    const result = checkTemplateFile('upload.vue', source).find(({ ruleId }) => ruleId === 'a11y-missing-form-label');
    assert.ok(result);
    assert.equal(!!result.contextualReason, contextual, source);
  }
});

test('skipped headings in test HTML remain available as contextual advice', () => {
  for (const file of ['evaluations/fixtures/provider/page.html', 'app/page.html']) {
    const [result] = checkTemplateFile(file, '<section><h1>Inbox</h1><h4>Message</h4></section>');
    assert.equal(result.ruleId, 'a11y-heading-level-skipped');
    assert.equal(!!result.contextualReason, file.includes('fixtures'));
  }
});

test('input-missing-autocomplete treats a controlled value as an empty field and other computed values as data', () => {
  const ruleId = 'a11y-input-missing-autocomplete';
  assertJsx(
    ruleId,
    [
      '<label>Email <input type="email" value={email} onChange={(event) => setEmail(event.target.value)} /></label>',
      '<input type="email" value={email} onInput={update} aria-label="Email" />',
    ],
    [
      '<input type="email" value={email} aria-label="Email" />',
      '<input type="email" defaultValue={saved} aria-label="Email" />',
      '<input type="email" value={email} onChange={null} aria-label="Email" />',
      '<input type="email" defaultValue={saved} onChange={update} aria-label="Email" />',
      '<input type="email" value="a@b.c" onChange={update} aria-label="Email" />',
    ],
  );
  const vue = (input: string) => `<template><label>Email ${input}</label></template>`;
  assertTemplate(
    'Form.vue',
    ruleId,
    [vue('<input type="email" v-model="email">'), vue('<input type="email" :value="email" @input="update">')],
    [vue('<input type="email" :value="email">'), vue('<input type="email" :defaultValue="saved" @input="update">')],
  );
  const svelte = (input: string) => `<label>Email ${input}</label>`;
  assertTemplate(
    'Form.svelte',
    ruleId,
    [svelte('<input type="email" bind:value={email}>'), svelte('<input type="email" value={email} on:input={update}>')],
    [svelte('<input type="email" value={email}>')],
  );
});

test('media-autoplay uses React truthiness for literal autoplay props', () => {
  for (const sample of ['<video autoPlay="false" />', '<video autoPlay={"0"} />', '<video autoPlay={1} />']) {
    assert.deepEqual(
      jsxFindings(sample).map(({ ruleId, line, column }) => [ruleId, line, column]),
      [['a11y-media-autoplay', 1, 15]],
    );
  }
  for (const sample of [
    '<video autoPlay="" />',
    '<video autoPlay={""} />',
    '<video autoPlay={0} />',
    '<video autoPlay={-0} />',
  ])
    assert.deepEqual(jsxFindings(sample), []);
});

test('heading-level-skipped does not compare headings rendered by a callback with outside headings', () => {
  assertJsx(
    'a11y-heading-level-skipped',
    ['<main><h2>A</h2><h4>B</h4></main>', 'memo(() => <main><h2>A</h2><h4>B</h4></main>)'],
    ['<main><h2>A</h2>{items.map((item) => <h1>{item}</h1>)}<h3>B</h3></main>'],
  );
});

test('heading-level-skipped treats markup with spread attributes as uncertain', () => {
  assertJsx(
    'a11y-heading-level-skipped',
    [],
    [
      '<main><h2>A</h2><h4 {...{hidden: true}}>B</h4></main>',
      '<main><h2>A</h2><section {...{hidden: true}}><h4>B</h4></section></main>',
      '<main><h2>A</h2><div hidden {...{hidden: false}}><h3>B</h3></div><h4>C</h4></main>',
    ],
  );
});

test('heading-level-skipped treats custom component children as uncertain', () => {
  assertJsx(
    'a11y-heading-level-skipped',
    [],
    [
      '<main><h2>A</h2><Card><h1>Unused</h1></Card><h3>B</h3></main>',
      '<main><h2>A</h2><Card><section><h1>Unused</h1></section></Card><h3>B</h3></main>',
      '<main><h2>A</h2><Card hidden><h3>B</h3></Card><h4>C</h4></main>',
    ],
  );
});

test('heading-level-skipped flags a jump of more than one level within one root', () => {
  assertJsx(
    'a11y-heading-level-skipped',
    [
      '<main><h2>A</h2><h4>B</h4></main>',
      '<main><h1>A</h1><section><h3>B</h3></section></main>',
      '<main><h2>A</h2><div role="heading" aria-level="4">B</div></main>',
      '<main><h2>A</h2><div role="future heading" aria-level="4">B</div></main>',
      '<main><div role="heading">A</div><h4>B</h4></main>',
      '<main><h2>A</h2><h3 role="tab">B</h3><h4>C</h4></main>',
      '<main><h2>A</h2><h4 hidden>X</h4><h4>C</h4></main>',
    ],
    [
      '<main><h2>A</h2><h3>B</h3></main>',
      '<main><h2>A</h2><h2>B</h2></main>',
      '<main><h3>A</h3><h1>B</h1></main>',
      '<main><h4>Only</h4></main>',
      '<main><h2>A</h2><Card /><h4>B</h4></main>',
      '<main><h2>A</h2><Heading level={3} /></main>',
      '<main><h2>A</h2><h4 hidden>B</h4></main>',
      '<main><h2>A</h2><h4 aria-hidden="true">B</h4><h3>C</h3></main>',
      '<main><h2>A</h2><div hidden><h5>B</h5></div></main>',
      '<main><h2>A</h2><div role="heading" aria-level="3">B</div><h4>C</h4></main>',
      '<main><h2>A</h2><div role="future heading" aria-level="3">B</div><h4>C</h4></main>',
      '<main><h1>A</h1><div role="button heading" aria-level="4">B</div></main>',
      '<main><h3 role="heading">A</h3><h4>B</h4></main>',
      '<main><h2>A</h2><div role="heading" aria-level={level}>B</div><h5>C</h5></main>',
      '<main><h2>A</h2>{wide ? <h2>B</h2> : <h4>C</h4>}</main>',
      '<main><h2>A</h2>{wide && <h4>B</h4>}</main>',
      '<main><h2>A</h2>{wide && <h3>B</h3>}<h4>C</h4></main>',
    ],
  );
  assertTemplate(
    'page.html',
    'a11y-heading-level-skipped',
    ['<body><h1>A</h1><h3>B</h3></body>'],
    ['<body><h1>A</h1><h2>B</h2><h3>C</h3></body>', '<body><h1>{{ a }}</h1><h4>B</h4></body>'],
  );
  const vueHeadings = (body: string) => templateRuleIds('Page.vue', `<template><div>${body}</div></template>`);
  assert.deepEqual(vueHeadings('<h2>A</h2><h4 v-if="a">B</h4>'), []);
  assert.deepEqual(vueHeadings('<h2 v-if="a">A</h2><h4 v-else>B</h4>'), []);
  assert.deepEqual(vueHeadings('<h2>A</h2><h4 hidden>B</h4>'), []);
  assert.deepEqual(templateRuleIds('a.component.html', '<h2>A</h2><h4 *ngIf="a">B</h4>'), []);
  assert.deepEqual(templateRuleIds('Page.svelte', '{#if a}<h2>A</h2>{:else}<h4>B</h4>{/if}'), []);
  assert.deepEqual(templateRuleIds('Page.svelte', '<main><h2>A</h2><h4>B</h4></main>'), ['a11y-heading-level-skipped']);
  assert.deepEqual(templateRuleIds('Page.vue', '<template><div><h2>A</h2><h5>B</h5></div></template>'), [
    'a11y-heading-level-skipped',
  ]);
});

test('inert and fallback content cannot introduce or bridge a heading gap', () => {
  for (const tag of ['template', 'noscript', 'iframe']) {
    const headings = (inner: number, last: number) =>
      templateRuleIds(
        'page.html',
        `<main><h1>A</h1><${tag}><h${inner}>B</h${inner}></${tag}><h${last}>C</h${last}></main>`,
      ).filter((rule) => rule === 'a11y-heading-level-skipped');
    assert.equal(headings(4, 2).length, 0, tag);
    assert.equal(headings(2, 3).length, 1, tag);
  }
});

test('optional headings can bridge a gap only in a reachable sequence', () => {
  assertJsx(
    'a11y-heading-level-skipped',
    [
      '<main><h1>A</h1>{show && <h3>B</h3>}<h4>C</h4></main>',
      '<main><h1>A</h1>{deep && <h3>B</h3>}{show && <h2>C</h2>}<h4>D</h4></main>',
    ],
    [
      '<main><h1>A</h1>{show && <h2>B</h2>}{deep && <h3>C</h3>}<h4>D</h4></main>',
      '<main><h2>A</h2>{show ? <h2>B</h2> : <h3>C</h3>}<h4>D</h4></main>',
    ],
  );
});

test('heading-level-skipped reads Angular control-flow branches and Svelte else branches from the element model', () => {
  for (const condition of ['title === "("', 'ready /* ) */', 'ready // (\n']) {
    const source = `<div>@if (${condition}) { <h2>A</h2> } @else { <h4>B</h4> }</div>`;
    assert.deepEqual(templateRuleIds('a.component.html', source), [], condition);
  }
  for (const prose of ["(it's fine)", '(https://example.com)']) {
    const source = `<div>@if (start) { <p>Intro</p> } <p>${prose}</p> @if (show()) { <h1>A</h1> } @else if (other) { <h3>B</h3> }</div>`;
    assert.deepEqual(templateRuleIds('a.component.html', source), [], prose);
  }
  for (const literal of ['&#125;', "{{ '}' }}"]) {
    const source = `<div><h1>A</h1>@if (show) { ${literal} <h3>B</h3> }</div>`;
    assert.deepEqual(templateRuleIds('a.component.html', source), [], literal);
  }
  const conditional = '<div><h1>A</h1>@if (show) { <h2>B</h2> }<h4>C</h4></div>';
  assert.deepEqual(templateRuleIds('a.component.html', conditional), ['a11y-heading-level-skipped']);
  assert.deepEqual(templateRuleIds('a.component.html', conditional.replaceAll('h4', 'h3')), []);
  const angularSwitch = [
    '<div>@switch (level) {',
    '  @case (1) { <h1 i18n>Title</h1> }',
    '  @case (3) { <h3 i18n>Title</h3> }',
    '  @default { <h5 i18n>Title</h5> }',
    '}</div>',
  ].join('\n');
  assert.deepEqual(templateRuleIds('level.component.html', angularSwitch), []);
  assert.deepEqual(
    templateRuleIds('a.component.html', '<div>@if (a) { <h2>A</h2> } @else { <h4>B</h4> }<h1>C</h1><h3>D</h3></div>'),
    ['a11y-heading-level-skipped'],
  );
  assert.deepEqual(templateRuleIds('a.component.html', '<div><h1>Mail me@if.dev</h1><h3>D</h3></div>'), [
    'a11y-heading-level-skipped',
  ]);
  const svelte = '<main>{#if user}<p>Hi</p>{:else}<p>Guest</p>{/if}\n<h1>Title</h1><h4>Skipped</h4></main>';
  assert.deepEqual(templateRuleIds('headings.svelte', svelte), ['a11y-heading-level-skipped']);
});

test('document markup distinguishes blank autocomplete and zoom restrictions from explicit policies', () => {
  const input = '<input name="email" type="email" aria-label="Your email"';
  for (const [value, expected] of [
    ['""', true],
    ['"  "', true],
    ['"email"', false],
    ['"off"', false],
  ] as const) {
    const found = checkTemplateFile('form.html', input + ' autocomplete=' + value + '>');
    assert.deepEqual(
      found.map(({ ruleId, line, column }) => [ruleId, line, column]),
      expected ? [['a11y-input-missing-autocomplete', 1, 1]] : [],
    );
  }
  for (const [policy, expected] of [
    ['off', false],
    ['on', true],
  ] as const) {
    for (const source of [
      `<form autocomplete="${policy}">\n  ${input} autocomplete=""></form>`,
      `<form id="prefs" autocomplete="${policy}"></form>\n  ${input} form="prefs" autocomplete="">`,
    ]) {
      assert.deepEqual(
        checkTemplateFile('form.html', source).map(({ ruleId, line, column }) => [ruleId, line, column]),
        expected ? [['a11y-input-missing-autocomplete', 2, 3]] : [],
      );
    }
  }
  const conditional =
    'condition ? <form id="prefs" autoComplete="on" /> : <form id="prefs" autoComplete="off"><input form="prefs" type="email" aria-label="Email" autoComplete="" /></form>';
  assert.deepEqual(jsxRuleIds(conditional), []);
  assert.ok(!jsxRuleIds(input + ' autoComplete={token} />').includes('a11y-input-missing-autocomplete'));
  assert.deepEqual(
    checkTemplateFile('page.html', '<meta name="viewport" content="user-scalable = FALSE">').map(
      ({ ruleId, line, column }) => [ruleId, line, column],
    ),
    [['a11y-viewport-zoom-disabled', 1, 1]],
  );
  assert.deepEqual(templateRuleIds('page.html', '<meta name="viewport" content="user-scalable=yes">'), []);
  assert.deepEqual(templateRuleIds('page.html', '<video autoplay muted="false"></video>'), []);
});
