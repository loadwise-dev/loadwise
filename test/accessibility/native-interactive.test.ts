import assert from 'node:assert/strict';
import test from 'node:test';
import { jsxDocument } from '../../lib/accessibility/jsx-elements.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import ts from 'typescript';
import { checkTemplateFile } from './check-template-file.js';

const missingName = 'a11y-button-missing-name';
const nestedInteractive = 'a11y-nested-interactive';
const nestedControls = 'a11y-nested-interactive';

function templateFindings(file: string, source: string, rule: string) {
  return checkTemplateFile(file, source).filter(({ ruleId }) => ruleId === rule);
}

function jsxFindings(source: string, rule: string) {
  const file = 'App.tsx';
  return checkMarkup(jsxDocument(ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true), file)).filter(
    ({ ruleId }) => ruleId === rule,
  );
}

test('naming distinguishes uncertain visibility from rendered branches', () => {
  for (const [condition, count] of [
    ['false', 0],
    ['visible', 0],
    ['true', 1],
  ] as const) {
    const source = `<template><div v-show="${condition}"><button></button></div></template>`;
    assert.equal(templateFindings('Page.vue', source, missingName).length, count, source);
  }
  for (const [condition, count] of [
    ['ready; then other', 0],
    ['ready; else other', 1],
    ['ready', 1],
  ] as const) {
    const source = `<button *ngIf="${condition}"></button>`;
    assert.equal(templateFindings('page.component.html', source, missingName).length, count, source);
  }
  assert.deepEqual(jsxFindings('<button style={{ display: "var(--display)" }} />', missingName), []);
});

test('native buttons without text or visible children need an accessible name', () => {
  const hiddenIcon = '<svg aria-hidden="true"><path d="M 0 1"></path></svg>';
  const unlabelled = `<button type="button">${hiddenIcon}</button>`;
  for (const [file, source] of [
    ['page.html', '<button type="button"></button>'],
    ['page.html', unlabelled],
    ['Page.vue', `<template>${unlabelled}</template>`],
  ])
    assert.equal(templateFindings(file, source, missingName).length, 1, source);

  for (const source of [
    `<button aria-label="Search">${hiddenIcon}</button>`,
    '<label for="search">Search</label><button id="search"></button>',
    '<button aria-labelledby="search"></button>',
    '<button title="Search"></button>',
    '<button>Search</button>',
    '<button><span>Search</span></button>',
    '<iframe><button> </button></iframe>',
  ])
    assert.deepEqual(templateFindings('page.html', source, missingName), [], source);

  for (const source of [
    '<template><button>{{ label }}</button></template>',
    '<template><button v-text="label"></button></template>',
    '<template><button><slot /></button></template>',
    '<template><button><template v-if="show">Search</template></button></template>',
    '<template><button v-bind="attrs"></button></template>',
    '<template><Panel><button /></Panel></template>',
  ])
    assert.deepEqual(templateFindings('Page.vue', source, missingName), [], source);

  // A template branch or loop body renders as written whenever it renders, like a JSX branch or list item.
  for (const [file, source] of [
    ['Page.vue', '<template><button v-if="show"></button></template>'],
    ['Page.vue', '<template><template v-if="show"><button></button></template></template>'],
    [
      'Page.vue',
      '<template><div v-if="open"><button @click="close"><i class="fa fa-times"></i></button></div></template>',
    ],
    [
      'List.svelte',
      '{#each items as item}<button on:click={() => remove(item)}><i class="fa fa-trash"></i></button>{/each}',
    ],
    ['Open.svelte', '{#if open}<button on:click={close}><i class="fa fa-times"></i></button>{/if}'],
  ])
    assert.equal(templateFindings(file, source, missingName).length, 1, source);

  const jsx = `const view = <main>
    <button type="button"><svg aria-hidden={true} /></button>
    <button type="button">{label}</button>
    <button type="button"><Icon /></button>
    <button type="button" {...props}><svg aria-hidden /></button>
    <button type="button"><>{label}</></button>
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingName).map(({ line }) => line),
    [2],
  );
  assert.deepEqual(templateFindings('page.astro', '<button>{label}</button>', missingName), []);
  assert.equal(templateFindings('page.astro', '<button><i class="fa fa-trash"></i></button>', missingName).length, 1);
  assert.deepEqual(
    templateFindings('page.astro', '<button><i class="fa fa-trash"></i> Delete</button>', missingName),
    [],
  );
});

test('directives and library attributes that may render the button text leave the name open', () => {
  for (const source of [
    '<button th:text="#{save}"></button>',
    '<button th:utext="${label}"></button>',
    '<button data-th-text="#{save}"></button>',
    '<button data-i18n="save"></button>',
    '<button data-i18n-key="save"></button>',
    '<button data-l10n-id="save"></button>',
    '<button ng-bind="vm.label"></button>',
    '<button data-bind="text: label"></button>',
    '<button translate="ACTIONS.SAVE"></button>',
    '<button label="Save"></button>',
  ])
    assert.deepEqual(templateFindings('page.html', source, missingName), [], source);

  for (const source of [
    `<template><button v-t="'actions.save'"></button></template>`,
    '<template><button v-safe-html="label"></button></template>',
    '<template><button v-dompurify-html="label"></button></template>',
  ])
    assert.deepEqual(templateFindings('Page.vue', source, missingName), [], source);

  for (const source of [
    '<button pButton type="button" label="Save" icon="pi pi-check"></button>',
    '<button pButton [label]="saveLabel"></button>',
    `<button [translate]="'ACTIONS.SAVE'"></button>`,
    '<button translate="ACTIONS.SAVE"></button>',
  ]) {
    assert.deepEqual(templateFindings('App.component.html', source, missingName), [], source);
    const inline = checkMarkup(templateDocument('app.component.ts', source, 'angular'));
    assert.deepEqual(
      inline.filter(({ ruleId }) => ruleId === missingName),
      [],
      source,
    );
  }

  assert.deepEqual(templateFindings('Page.svelte', '<button use:t={"save"}></button>', missingName), []);

  // The native `translate` values and an empty label supply no text.
  for (const source of [
    '<button translate="no"></button>',
    '<button translate></button>',
    '<button label=""></button>',
  ])
    assert.equal(templateFindings('page.html', source, missingName).length, 1, source);
});

test('statically inert buttons and buttons in statically inert containers are outside the name check', () => {
  for (const source of ['<button inert></button>', '<main inert><button></button></main>'])
    assert.deepEqual(templateFindings('page.html', source, missingName), [], source);
  assert.equal(templateFindings('page.html', '<button disabled></button>', missingName).length, 1);
  assert.equal(templateFindings('page.html', '<button></button>', missingName).length, 1);
  const jsx = `const view = <main>
    <button inert />
    <section inert><button /></section>
    <button inert={false} />
    <button disabled />
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingName).map(({ line }) => line),
    [4, 5],
  );
});

test('Astro leaves button-name conclusions open without direct text evidence', () => {
  for (const source of ['<button set:text="Search" />', '<button />'])
    assert.deepEqual(templateFindings('page.astro', source, missingName), [], source);
  assert.equal(templateFindings('page.html', '<button></button>', missingName).length, 1);
});

test('button names are checked inside open dialogs while statically closed dialogs are skipped', () => {
  assert.deepEqual(templateFindings('page.html', '<dialog><button></button></dialog>', missingName), []);
  assert.equal(templateFindings('page.html', '<dialog open><button></button></dialog>', missingName).length, 1);
  const jsx = `const view = <main>
    <dialog><button /></dialog>
    <dialog open={false}><button /></dialog>
    <dialog open><button /></dialog>
    <dialog open={dialogIsOpen}><button /></dialog>
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingName).map(({ line }) => line),
    [4, 5],
  );
});

test('buttons hidden by an inline display declaration do not need a name', () => {
  for (const source of [
    '<button style="display:none"></button>',
    '<main style="color: red; display: none !important"><button></button></main>',
    '<main style="/* visibility */ display:none"><button></button></main>',
  ])
    assert.deepEqual(templateFindings('page.html', source, missingName), [], source);
  assert.equal(
    templateFindings('page.html', '<main style="display:block"><button></button></main>', missingName).length,
    1,
  );
});

test('non-visible inline visibility defers the button-name check', () => {
  const vue = '<template><button style="visibility:hidden"></button></template>';
  assert.deepEqual(templateFindings('Page.vue', vue, missingName), []);
  assert.deepEqual(
    templateFindings('Page.vue', vue.replace('hidden', 'visible'), missingName).map(({ ruleId, line, column }) => [
      ruleId,
      line,
      column,
    ]),
    [[missingName, 1, 11]],
  );

  const jsx = `const view = <main>
    <button style="visibility: hidden" />
    <section style="color: red; visibility: collapse !important"><button /></section>
    <section style="visibility: visible !important"><button /></section>
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingName).map(({ line }) => line),
    [4],
  );
});

test('SVG presentation display hides descendants without changing HTML display attributes', () => {
  const hidden = '<svg display="none"><foreignObject><button></button></foreignObject></svg>';
  assert.deepEqual(templateFindings('page.html', hidden, missingName), []);
  for (const [source, column] of [
    [hidden.replace('none', 'inline'), 38],
    ['<div display="none"><button></button></div>', 21],
    ['<svg><foreignObject><div display="none"><button></button></div></foreignObject></svg>', 41],
  ] as const)
    assert.deepEqual(
      templateFindings('page.html', source, missingName).map(({ ruleId, line, column }) => [ruleId, line, column]),
      [[missingName, 1, column]],
      source,
    );
});

test('standalone HTML ignores a button slash inside foreignObject like it does outside SVG', () => {
  for (const source of ['<svg><foreignObject><button/>Save</button></foreignObject></svg>', '<button/>Save</button>'])
    assert.deepEqual(templateFindings('page.html', source, missingName), [], source);
});

test('standalone HTML ignores a button slash inside MathML text integration points', () => {
  assert.deepEqual(
    templateFindings('page.html', '<math><mtext><button/>Save</button></mtext></math>', missingName),
    [],
  );
  assert.equal(templateFindings('page.html', '<math><mtext><button></button></mtext></math>', missingName).length, 1);
  assert.deepEqual(
    templateFindings('page.html', '<svg><mtext><button/><a href="/help">Help</a></mtext></svg>', nestedInteractive),
    [],
  );
});

test('the name check skips buttons in initially hidden popovers', () => {
  assert.deepEqual(templateFindings('page.html', '<div popover="manual"><button></button></div>', missingName), []);
  assert.deepEqual(templateFindings('page.html', '<button popover></button>', missingName), []);
  assert.equal(templateFindings('page.html', '<button popovertarget="panel"></button>', missingName).length, 1);
  assert.deepEqual(jsxFindings('const view = <div popover><button /></div>;', missingName), []);
});

test('collapsed details keep the first summary visible and hide the remaining content', () => {
  const markup = `<details>
  <summary><button></button></summary>
  <summary><button></button></summary>
  <div><button></button></div>
</details>`;
  assert.deepEqual(
    templateFindings('page.html', markup, missingName).map(({ line }) => line),
    [2],
  );
  const open = markup.replace('<details>', '<details open>');
  assert.deepEqual(
    templateFindings('page.html', open, missingName).map(({ line }) => line),
    [2, 3, 4],
  );

  const jsx = `const view = <main>
    <details><button /></details>
    <details open={false}><button /></details>
    <details open={isOpen}><button /></details>
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingName).map(({ line }) => line),
    [4],
  );
});

test('a conditional first summary does not make a later Vue summary eligible', () => {
  const source = `<template>
  <details>
    <summary v-show="show">More</summary>
    <summary><button></button></summary>
  </details>
</template>`;
  assert.deepEqual(templateFindings('Page.vue', source, missingName), []);
});

test('components before a native summary can occupy the first summary position', () => {
  const jsx = `const view = <main>
    <details><Summary /><summary><button /></summary></details>
    <details><summary><button /></summary><Summary /></details>
    <details><div /><summary><button /></summary></details>
    <details open><Summary /><summary><button /></summary></details>
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingName).map(({ ruleId, line, column }) => [ruleId, line, column]),
    [
      [missingName, 3, 23],
      [missingName, 4, 30],
      [missingName, 5, 39],
    ],
  );
});

test('presentational roles do not remove the name requirement for focusable buttons', () => {
  for (const role of ['none', 'presentation']) {
    assert.equal(jsxFindings(`const view = <button role="${role}" />;`, missingName).length, 1);
    assert.equal(jsxFindings(`const view = <button role="${role}" disabled />;`, missingName).length, 0);
  }
});

test('nested native controls of the same kind are actionable in JSX', () => {
  for (const source of [
    '<button><button>Submit</button></button>',
    '<a href="/items"><a href="/items/new">Add</a></a>',
  ])
    assert.equal(jsxFindings(`const view = ${source};`, nestedControls).length, 1);
});

test('native anchor and button nesting reports the inner tag and relates the outer tag', () => {
  for (const [source, column] of [
    ['<a href="/details"><button>Buy</button></a>', 20],
    ['<button><a href="/details">Buy</a></button>', 9],
  ] as const) {
    const results = templateFindings('page.html', source, nestedControls);
    assert.equal(results.length, 1, source);
    assert.equal(results[0].column, column);
    assert.deepEqual(results[0].related, [{ file: 'page.html', line: 1, column: 1 }]);
  }

  for (const source of [
    '<a><button>Buy</button></a>',
    '<a href="/details">Details</a><button>Buy</button>',
    '<a href="/details"><template><button>Buy</button></template></a>',
    '<label><input></label>',
  ])
    assert.deepEqual(templateFindings('page.html', source, nestedControls), [], source);

  const vue = '<template><button><a href="/details">Buy</a></button></template>';
  assert.equal(templateFindings('Page.vue', vue, nestedControls).length, 1);
  for (const source of [
    '<template><a :href="target"><button>Buy</button></a></template>',
    '<template><a href="/details"><button v-if="show">Buy</button></a></template>',
    '<template><a href="/details"><template v-if="show"><button>Buy</button></template></a></template>',
    '<template><a href="/details"><Panel><button>Buy</button></Panel></a></template>',
  ])
    assert.deepEqual(templateFindings('Page.vue', source, nestedControls), [], source);

  const jsx = `const controls = <main>
    <a href="/details"><button>Buy</button></a>
    <a href="/details"><Widget><button>Buy</button></Widget>{show && <button>Buy</button>}</a>
    <a href="/details" hint={<button>Buy</button>}>Details</a>
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, nestedControls).map(({ line }) => line),
    [2],
  );

  assert.deepEqual(templateFindings('page.astro', '<a href="/details">{<button>Buy</button>}</a>', nestedControls), []);

  for (const block of ['{#if show}<button>Buy</button>{/if}', '{#each items as item}<button>Buy</button>{/each}'])
    assert.deepEqual(templateFindings('Page.svelte', `<a href="/details">${block}</a>`, nestedControls), [], block);
  assert.equal(
    templateFindings('Page.svelte', '<a href="/details"><button>Buy</button></a>', nestedControls).length,
    1,
  );
});

test('a hidden attribute with an inline style does not prove the content hidden', () => {
  const source = '<template><button><span hidden style="display:block">Save</span></button></template>';
  assert.deepEqual(templateFindings('Page.vue', source, missingName), []);
});

test('buttons inside unrendered Svelte snippets and Angular ng-templates are not reported', () => {
  assert.equal(templateFindings('Page.svelte', '<div><button></button></div>', missingName).length, 1);
  assert.deepEqual(
    templateFindings('Page.svelte', '<div>{#snippet action()}<button></button>{/snippet}</div>', missingName),
    [],
  );
  assert.equal(templateFindings('App.component.html', '<button></button>', missingName).length, 1);
  assert.deepEqual(
    templateFindings('App.component.html', '<ng-template><button></button></ng-template>', missingName),
    [],
  );
});

test('a button template passed to a render prop gets its name from the component', () => {
  const source = `const args = { 'aria-label': 'Open profile', render: <button type="button" /> };
const view = <Avatar render={<button type="button" />} />;
function Card({ onClick }) {
  const getContentOwner = () => <button type="button" onClick={onClick} />;
  return <Card.Content render={getContentOwner()}>Open</Card.Content>;
}
const standalone = <button type="button"><svg aria-hidden="true" /></button>;
const other = { content: <button type="button" /> };
const unrelated = () => <button type="button" />;
const slotted = <Card.Content slot={unrelated()} />;`;
  assert.deepEqual(
    jsxFindings(source, missingName).map(({ line }) => line),
    [7, 8, 9],
  );
});

test('JSX attributes do not supply the text of native buttons', () => {
  const source = `const view = <main>
    <button data-tooltip={<span>Delete</span>}><svg aria-hidden="true" /></button>
    <button data-tooltip={<span>Delete</span>}>Delete</button>
    <button children={<span>Delete</span>} />
    <button aria-label="Delete" data-tooltip={<span>Delete</span>} />
  </main>;`;
  assert.deepEqual(
    jsxFindings(source, missingName).map(({ line }) => line),
    [2],
  );
});

test('icon-font buttons and blank ARIA names are reported; text, labels and uncertain icons are not', () => {
  const source = `const view = <main>
  <button type="button"><i className="fa fa-trash" /></button>
  <button type="button"><span className="icon icon-close"></span></button>
  <button type="button"><i className="bi bi-x" aria-hidden="true" /><span className="material-icons" /></button>
  <button type="button" aria-label=""><svg aria-hidden="true" /></button>
  <button type="button" aria-labelledby=" "><i className="fa fa-x" /></button>
  <button type="button" aria-label="Delete"><i className="fa fa-trash" /></button>
  <button type="button"><i className="fa fa-trash" /><span className="sr-only">Delete</span></button>
  <button type="button" title="Delete"><i className="fa fa-trash" /></button>
  <button type="button"><i className="fa fa-trash">Delete</i></button>
  <button type="button"><i className="fa fa-trash" aria-label="Delete" /></button>
  <button type="button"><span className="label" /></button>
  <button type="button"><span className={iconClass} /></button>
  <button type="button"><i>{label}</i></button>
  <button type="button"><i {...iconProps} /></button>
  <button type="button"><img src="/undo.svg" alt="" /></button>
  <button type="button"><img src="/undo.svg" alt="Undo" /></button>
  <button type="button"><img src="/undo.svg" alt="" title="Undo" /></button>
  <button type="button"><img src="/undo.svg" alt={altText} /></button>
</main>;`;
  assert.deepEqual(
    jsxFindings(source, missingName).map(({ line }) => line),
    [2, 3, 4, 5, 6, 16],
  );
  for (const markup of ['<button><i class="fa fa-trash"></i></button>', '<button><span class="icon"></span></button>'])
    assert.equal(templateFindings('page.html', markup, missingName).length, 1, markup);
  for (const markup of [
    '<button><i class="fa fa-trash">Delete</i></button>',
    '<button aria-label="Delete"><i class="fa fa-trash"></i></button>',
  ])
    assert.deepEqual(templateFindings('page.html', markup, missingName), [], markup);
  assert.deepEqual(
    templateFindings('Page.vue', '<template><button><i>{{ label }}</i></button></template>', missingName),
    [],
  );
});

test('icon classes on an empty span match whole Font Awesome and icon tokens only', () => {
  const button = (classes: string) => `<button><span class="${classes}"></span></button>`;
  for (const classes of [
    'fa',
    'fas',
    'far',
    'fab',
    'fal',
    'fad',
    'fat',
    'fa-solid',
    'icon',
    'icons',
    'material-icons',
    'icon_close',
    'my-icon-x',
  ])
    assert.equal(templateFindings('page.html', button(classes), missingName).length, 1, classes);
  for (const classes of ['fan', 'fare', 'lexicon', 'silicon', 'iconify'])
    assert.deepEqual(templateFindings('page.html', button(classes), missingName), [], classes);
});

test('a JSX branch or list item renders its button as written, so a missing name is reported', () => {
  const source = `const view = <main>
  {open && <button type="button" onClick={close}><svg aria-hidden="true" /></button>}
  {items.map((item) => <button key={item.id} type="button"><svg aria-hidden="true" /></button>)}
  {items.map((item) => <li key={item.id}><button type="button" /></li>)}
  {items.map((item) => <button key={item.id} type="button" aria-label={item.label}><svg aria-hidden="true" /></button>)}
  {open ? <button type="button">Close</button> : null}
  <Menu.Item>{({ active }) => <button type="button" />}</Menu.Item>
  <Tooltip trigger={open && <button type="button" />} />
  {items.map((item) => <button key={item.id} type="button" aria-hidden={item.hidden} />)}
  {addLabel(() => <button type="button" />)}
</main>;`;
  assert.deepEqual(
    jsxFindings(source, missingName).map(({ line }) => line),
    [2, 3, 4],
  );
});
