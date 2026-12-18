import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import ts from 'typescript';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/accessibility/analyze.js';
import { tempDirectory } from '../shared/temp-project.js';
import { jsxDocument } from '../../lib/accessibility/jsx-elements.js';
import { checkTemplateFile } from './check-template-file.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import buttonFixes from '../../lib/accessibility/site-fixes/buttons.js';
import { createFileCache } from '../../lib/performance/site-fix.js';
import type { Finding } from '../../lib/shared/types.js';

function check(jsx: string, file = 'src/App.tsx'): Finding[] {
  const sourceFile = ts.createSourceFile(
    file,
    `const view = (${jsx});`,
    ts.ScriptTarget.Latest,
    true,
    ts.ScriptKind.TSX,
  );
  return checkMarkup(jsxDocument(sourceFile, file));
}

function ruleIds(jsx: string): string[] {
  return check(jsx).map(({ ruleId }) => ruleId);
}

test('capture clicks and ineffective focus exemptions keep their accessibility checks', () => {
  assertFlags('a11y-clickable-non-interactive', ['<div onClickCapture={activate}>Open</div>']);
  assertFlags('a11y-button-missing-type', ['<form><button onClickCapture={save}>Save</button></form>']);
  assertFlags('a11y-img-missing-alt', ['<area href="/map" role="presentation" />']);
  assertFlags('a11y-aria-hidden-focus', ['<div disabled aria-hidden="true" tabIndex={0} />']);
  assertSilent(['<img role="presentation" />', '<button disabled aria-hidden="true" tabIndex={0}>Save</button>']);
});

test('Svelte event attributes distinguish first cancellation from a late or unrelated call', () => {
  const button = (body: string) =>
    checkTemplateFile('Panel.svelte', '<form><button onclick={(e) => { ' + body + ' }}>Save</button></form>').filter(
      ({ ruleId }) => ruleId === 'a11y-button-missing-type',
    );
  assert.equal(button('e.preventDefault(); save();').length, 0);
  assert.equal(button('save(); e.preventDefault();').length, 1);
  assert.equal(button('other.preventDefault(); save();').length, 1);
  const handler = '<div onclick={open} onkeydown={() => {}}>Open</div>';
  assert.ok(
    checkTemplateFile('Panel.svelte', handler).some(({ ruleId }) => ruleId === 'a11y-clickable-non-interactive'),
  );
});

test('Astro preserves components and counts mixed-case native tags after non-ASCII text', () => {
  const markup = '🎉á<iMG SRC="logo.png"/><IMG/><img ALT="logo"/>';
  const images = checkTemplateFile('Panel.astro', markup).filter(({ ruleId }) => ruleId === 'a11y-img-missing-alt');
  assert.deepEqual(
    images.map(({ column }) => column),
    [4],
  );
  const controls =
    '<div onclick="event.stopPropagation()">Box</div><form><button onclick="event.preventDefault(); save()">Save</button></form>';
  assert.deepEqual(checkTemplateFile('Panel.astro', controls), []);
});

function assertFlags(ruleId: string, samples: readonly string[]): void {
  for (const sample of samples) assert.deepEqual(ruleIds(sample), [ruleId], sample);
}

function assertSilent(samples: readonly string[]): void {
  for (const sample of samples) assert.deepEqual(ruleIds(sample), [], sample);
}

function checkTypedJsx(lines: readonly string[]): Finding[] {
  const name = 'Subject.tsx';
  return withProgram(
    '',
    { [name]: lines.join('\n') },
    (program) => {
      const sourceFile = program.getSourceFiles?.().find((file) => path.basename(file.fileName) === name);
      assert.ok(sourceFile);
      return analyzeFile(program, sourceFile);
    },
    { jsx: ts.JsxEmit.Preserve },
  );
}

test('findings carry the document file and a 1-based position', () => {
  const [finding] = check('<img src="a.png" />');
  assert.equal(finding.file, 'src/App.tsx');
  assert.deepEqual([finding.line, finding.column], [1, 15]);
});

test('reports structurally malformed static language tags', () => {
  assertFlags('a11y-html-invalid-lang', [
    '<html lang="1234" />',
    '<html lang="en_US" />',
    '<html lang="en--GB" />',
    '<html lang="en-u" />',
    '<html lang="en-u-ca-gregory-U-co-phonebk" />',
    '<html lang="sl-rozaj-ROZAJ" />',
    '<html lang="english" />',
    '<html lang="chinese-CN" />',
  ]);
  assertFlags('a11y-html-missing-lang', ['<html lang="" />', '<html />']);
  assertSilent([
    '<html lang="en-US" />',
    '<html lang="en" />',
    '<html lang="zh-Hant" />',
    '<html lang="zh-Hant-TW" />',
    '<html lang="zh-cmn-Hans-CN" />',
    '<html lang="qaa" />',
    '<html lang="x-private-1" />',
    '<html lang="i-klingon" />',
    '<html lang="zh-min-nan" />',
    '<html lang="en-GB-oed" />',
    '<html lang="en&#45;US" />',
    '<html lang={currentLocale} />',
  ]);
});

test('img-missing-alt flags img, area and image inputs without alt', () => {
  assertFlags('a11y-img-missing-alt', [
    '<img src="a.png" />',
    '<img src={logo} />',
    '<img alt={null} />',
    '<img alt={false} />',
    '<img alt />',
    '<area alt={true} href="/x" />',
    '<input type="image" alt={void 0} src="go.png" />',
    '<area href="/x" />',
    '<input type="image" src="go.png" />',
  ]);
});

test('img-missing-alt accepts alt, decorative markup, hidden images, spreads and components', () => {
  assertSilent([
    '<img alt="Logo" />',
    '<img alt="" />',
    '<img alt={text} />',
    '<img aria-label="Logo" />',
    '<img aria-labelledby="caption" />',
    '<img role="presentation" />',
    '<img role="none" />',
    '<img aria-hidden="true" />',
    '<div aria-hidden="true"><img src="decorative.png" /></div>',
    '<section hidden><img src="decorative.png" /></section>',
    '<section hidden><area href="/rooms" /></section>',
    '<div aria-hidden="true"><area href="/rooms" tabIndex={-1} /></div>',
    '<img {...props} />',
    '<Image src="a.png" />',
    '<input type="text" aria-label="Name" />',
    '<area alt="Map" href="/x" />',
  ]);
});

test('image alternatives remain necessary when an ancestor does not prevent exposure or keyboard access', () => {
  for (const source of [
    '<div aria-hidden="false"><img /></div>',
    '<div aria-hidden="true"><img tabIndex={0} /></div>',
    '<div aria-hidden="true"><area href="/rooms" /></div>',
    '<div hidden="until-found"><img /></div>',
    '<div hidden style={{ display: "block" }}><img /></div>',
  ])
    assert.ok(ruleIds(source).includes('a11y-img-missing-alt'), source);
});

test('button-missing-type flags a typeless button with a click handler inside a form only', () => {
  assertFlags('a11y-button-missing-type', [
    '<form><button onClick={addRow}>Add</button></form>',
    '<form><div><button onClick={save}>Save</button></div></form>',
    '<button form="checkout" onClick={track}>Save</button>',
  ]);
  assertSilent([
    '<button onClick={save}>Save</button>',
    '<form onSubmit={save}><button>Save</button></form>',
    '<form><button type="button">Save</button></form>',
    '<form><button type={kind}>Save</button></form>',
    '<form><button {...props}>Save</button></form>',
    '<form><button disabled onClick={save}>Save</button></form>',
    '<form><button disabled="" onClick={save}>Save</button></form>',
    '<form><Button>Save</Button></form>',
  ]);
});

test('button-missing-type treats only global console logging as safe before cancellation', () => {
  const button =
    '<form><button onClick={event => { console.log("save"); event.preventDefault(); }}>Save</button></form>';
  assert.deepEqual(checkTypedJsx([`export const view = ${button};`]), []);
  for (const setup of [
    'const console = { log() { throw new Error("offline"); } };',
    'console.log = () => { throw new Error("offline"); };',
  ]) {
    const findings = checkTypedJsx([setup, `export const view = ${button};`]);
    assert.deepEqual(
      findings.map(({ ruleId }) => ruleId),
      ['a11y-button-missing-type'],
      setup,
    );
  }
});

test('button-missing-type stays silent when the click handler always prevents the default action', () => {
  assertSilent([
    '<form><button onClick={(event) => { event.preventDefault(); save(); }}>Save</button></form>',
    '<form><button onClick={event => event.preventDefault()}>Save</button></form>',
    '<form><button onClick={event => { event.stopPropagation(); event.preventDefault(); }}>Save</button></form>',
    '<form><button onClick={(event) => { const id = 42; event.preventDefault(); remove(id); }}>Remove</button></form>',
    '<form><button onClick={(event) => { const later = async () => { await load(); }; event.preventDefault(); later(); }}>Load</button></form>',
  ]);
  assertFlags('a11y-button-missing-type', [
    '<form><button onClick={event => { const id = row.id; event.preventDefault(); remove(id); }}>Remove</button></form>',
    '<form><button onClick={event => { const id = read(); event.preventDefault(); remove(id); }}>Remove</button></form>',
    '<form><button onClick={event => { event = other; event.preventDefault(); }}>Save</button></form>',
    '<form><button onClick={event => { event.preventDefault = noop; event.preventDefault(); }}>Save</button></form>',
    '<form><button onClick={(event) => { if (busy) event.preventDefault(); save(); }}>Save</button></form>',
    '<form><button onClick={async (event) => { await save(); event.preventDefault(); }}>Save</button></form>',
    '<form><button onClick={async (event) => { const items = (await load()).items; event.preventDefault(); }}>Load</button></form>',
    '<form><button onClick={async (event) => { save(await load()); event.preventDefault(); }}>Save</button></form>',
    '<form><button onClick={(event) => { save(); other.preventDefault(); }}>Save</button></form>',
  ]);
  const templateTypes = (file: string, source: string) =>
    checkTemplateFile(file, source).filter(({ ruleId }) => ruleId === 'a11y-button-missing-type');
  for (const [file, source] of [
    ['Rows.vue', '<template><form><button @click.prevent>Save</button></form></template>'],
    ['Rows.vue', '<template><form><button @click.prevent="">Save</button></form></template>'],
    ['Rows.svelte', '<form><button on:click|preventDefault>Save</button></form>'],
    ['Rows.vue', '<template><form><button @click.prevent="addRow">Add row</button></form></template>'],
    ['Rows.vue', '<template><form><button @click.stop.prevent="addRow">Add row</button></form></template>'],
    ['Rows.vue', '<template><form><button @click.prevent.ctrl="addRow">Add row</button></form></template>'],
    ['Rows.svelte', '<form><button on:click|preventDefault={save}>Save</button></form>'],
    ['rows.component.html', '<form><button (click)="$event.preventDefault(); save()">Save</button></form>'],
  ])
    assert.deepEqual(templateTypes(file, source), [], source);
  assert.equal(
    templateTypes('Rows.vue', '<template><form><button @click="addRow">Add</button></form></template>').length,
    1,
  );
  for (const handler of [
    'save(); $event.preventDefault()',
    "log('; $event.preventDefault();')",
    'if (ok) { save(); $event.preventDefault(); }',
  ]) {
    const source = `<form><button (click)="${handler}">Save</button></form>`;
    assert.equal(templateTypes('rows.component.html', source).length, 1, source);
  }
  for (const modifiers of ['preventDefault|self', 'self|preventDefault', 'preventDefault|trusted']) {
    const source = `<form><button on:click|${modifiers}={save}><span>Save</span></button></form>`;
    assert.equal(templateTypes('Rows.svelte', source).length, 1, source);
  }
  for (const guard of ['once', 'passive', 'ctrl', 'shift', 'alt', 'meta', 'exact', 'self', 'left', 'enter']) {
    const source = `<template><form><button @click.${guard}.prevent="addRow">Add</button></form></template>`;
    assert.equal(templateTypes('Rows.vue', source).length, 1, source);
  }
});

test('clickable-non-interactive flags a click handler with no role and no key handler', () => {
  assertFlags('a11y-clickable-non-interactive', [
    '<div onClick={open}>Open</div>',
    '<span onClick={open}>Open</span>',
    '<li onClick={open}>Open</li>',
    '<img alt="" onClick={open} />',
  ]);
});

test('clickable-non-interactive accepts roles, key handlers, native controls, hidden elements and spreads', () => {
  assertSilent([
    '<div onClick={(event) => event.stopPropagation()} />',
    '<div onClick={() => {}} />',
    '<div onClick={function () {}} />',
    '<div onClick={(event) => { event.preventDefault(); event.stopPropagation(); }} />',
    '<div role="button" tabIndex={0} onClick={open} onKeyDown={key} />',
    '<div role={role} onClick={open} />',
    '<div onClick={open} onKeyDown={key} />',
    '<div onClick={open} onKeyUp={key} />',
    '<div onClick={open} onKeyPress={key} />',
    '<div onClick={open} aria-hidden="true" />',
    '<div onClick={open} {...props} />',
    '<div>Static</div>',
    '<a onClick={open} href="/x">Open</a>',
    '<button type="button" onClick={open}>Open</button>',
    '<label onClick={open}>Name</label>',
    '<summary onClick={open}>More</summary>',
    '<Card onClick={open} />',
  ]);
});

test('JSX click handlers distinguish inert expressions from work hidden in a propagation call', () => {
  assertSilent([
    '<div onClick={() => null} />',
    '<div onClick={() => { return false; }} />',
    '<div onClick={event => void event.stopPropagation()} />',
    '<div onClick={event => { return event.preventDefault(); }} />',
  ]);
  assertFlags('a11y-clickable-non-interactive', [
    '<div onClick={event => event.stopPropagation(save())} />',
    '<div onClick={event => event.nativeEvent.stopPropagation(save())} />',
    '<div onClick={event => other.nativeEvent.preventDefault()} />',
    '<div onClick={event => event.controller.stopPropagation()} />',
    '<div onClick={() => getController().preventDefault()} />',
    '<div onClick={event => other.stopPropagation()} />',
    '<div onClick={() => void save()} />',
  ]);
  assertFlags('a11y-button-missing-type', [
    '<form><button onClick={event => event.stopPropagation()}>Close</button></form>',
    '<form><button onClick={event => event.nativeEvent.stopPropagation()}>Close</button></form>',
    '<form><button onClick={() => false}>Cancel</button></form>',
  ]);
  assertSilent([
    '<form><button onClick={event => { event.preventDefault(); event.stopPropagation(); }}>Cancel</button></form>',
    '<a onClick={event => event.stopPropagation()}>Details</a>',
    '<div onClick={event => event.nativeEvent.stopPropagation()} />',
    '<form><button onClick={event => event.nativeEvent.preventDefault()}>Close</button></form>',
  ]);
});

test('only a repeated React state reset on a single child makes a styled wrapper contextual', () => {
  const open = '<div className={active ? "pulse" : ""} onClick={() => reset(false)}>';
  const button = '<button onClick={() => reset(false)}>Copy</button>';
  const findings = checkTypedJsx([
    'import { useState as state } from "react";',
    'const [active, reset] = state(false);',
    'const [other, change] = state(false);',
    `const action = ${open}<Action onSaveSuccess={() => { notify(); reset(false); }} /></div>;`,
    `const native = ${open}${button}</div>;`,
    `const text = ${open}Dismiss${button}</div>;`,
    `const distinct = ${open}<Action onSaveSuccess={() => change(false)} /></div>;`,
    `const opposite = ${open}<Action onClick={() => reset(true)} /></div>;`,
    `const shadowed = ${open}<Action onClick={(reset) => reset(false)} /></div>;`,
    `const conditional = ${open}<Action onClick={() => { if (ready) reset(false); }} /></div>;`,
    `const disabled = ${open}<button disabled onClick={() => reset(false)}>Copy</button></div>;`,
    `const pointer = ${open}<Action onMouseDown={() => reset(false)} /></div>;`,
    `const independent = <div className={active ? "pulse" : ""} onClick={() => { save(); reset(false); }}>${button}</div>;`,
    `const dismiss = ${open}Dismiss</div>;`,
    `const differentStyle = <div className={other ? "pulse" : ""} onClick={() => reset(false)}>${button}</div>;`,
    `function local() { const [active, reset] = makeState(); return ${open}${button}</div>; }`,
    `const hidden = ${open}<button hidden onClick={() => reset(false)}>Copy</button></div>;`,
    `const inert = ${open}<Action inert onClick={() => reset(false)} /></div>;`,
    `const skipped = ${open}<button tabIndex={-1} onClick={() => reset(false)}>Copy</button></div>;`,
    `const unavailable = ${open}<Action aria-disabled="true" onClick={() => reset(false)} /></div>;`,
    `const nested = ${open.slice(0, -1)} onKeyDown={() => { return; <i hidden />; }}>${button}</div>;`,
    `const nestedHidden = ${open.slice(0, -1)} onKeyDown={() => { return; <i />; }}><Action hidden onClick={() => reset(false)} /></div>;`,
  ]).filter(({ ruleId }) => ruleId === 'a11y-clickable-non-interactive');
  assert.deepEqual(
    findings.filter((finding) => finding.contextualReason).map(({ line }) => line),
    [4, 5, 21],
  );
  assert.deepEqual(
    findings.filter((finding) => !finding.contextualReason).map(({ line }) => line),
    [6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 22],
  );
});

test('a wrapper click that repeats its only text field focus state is contextual', () => {
  const wrapper = (click: string, input: string, extra = '') =>
    `<div onClick={${click}}><label><span>{value}</span>${input}${extra}</label></div>`;
  const field = (props: string) => `<input ${props} />`;
  const focus = 'onFocus={() => { setEditing(!disabled); other?.(); }}';
  const examples: [string, boolean][] = [
    [wrapper('enable', field(`{...rest} disabled={disabled} ${focus}`)), true],
    [wrapper('() => setEditing(!disabled)', field(focus)), true],
    [wrapper('enable', field(`${focus} {...rest}`)), false],
    [wrapper('enable', field('onChange={update}')), false],
    [wrapper('enable', field('onFocus={() => setEditing(disabled)}')), false],
    [wrapper('enable', field('onFocus={() => setOther(!disabled)}')), false],
    [wrapper('() => { save(); setEditing(!disabled); }', field(focus)), false],
    [wrapper('enable', field(`${focus} disabled`)), false],
    [wrapper('enable', field(`${focus} disabled={busy}`)), false],
    [wrapper('enable', field(focus), field(focus)), false],
    [wrapper('enable', field(`${focus} hidden`)), false],
    [`<div onClick={enable}><label>{ready && ${field(focus)}}</label></div>`, false],
    [`<div onClick={enable}><fieldset disabled>${field(focus)}</fieldset></div>`, false],
  ];
  const findings = checkTypedJsx([
    'import { useState } from "react";',
    'declare const rest: object, ready: boolean, busy: boolean, value: string, disabled: boolean;',
    'declare function save(): void;',
    'declare const update: () => void, other: (() => void) | undefined;',
    'const [editing, setEditing] = useState(false);',
    'const [unused, setOther] = useState(false);',
    'const enable = () => setEditing(!disabled);',
    ...examples.map(([jsx], index) => `export const view${index} = ${jsx};`),
  ]).filter(({ ruleId }) => ruleId === 'a11y-clickable-non-interactive');
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [(line ?? 0) - 8, !!contextualReason]),
    examples.map(([, contextual], index) => [index, contextual]),
  );
});

test('unused event parameters and JSX comments do not change a wrapper reset', () => {
  const wrapper = (parameter: string, sibling = '') =>
    `<div className={active ? "pulse" : ""} onClick={(${parameter}) => reset(false)}>${sibling}<button onClick={() => reset(false)}>Copy</button></div>`;
  const findings = checkTypedJsx([
    'import { useState } from "react";',
    'const [active, reset] = useState(false);',
    ...[
      wrapper('event'),
      wrapper('', '{/* Copy action */}'),
      wrapper('reset'),
      wrapper('event = save()'),
      wrapper('{ target }'),
      wrapper('...args'),
      wrapper('', '{renderOther()}'),
    ].map((jsx) => `${jsx};`),
  ]).filter(({ ruleId }) => ruleId === 'a11y-clickable-non-interactive');
  assert.deepEqual(
    findings.map(({ contextualReason }) => !!contextualReason),
    [true, true, false, false, false, false, false],
  );
});

test('a wrapper can delegate its reset only to a button that can receive keyboard input', () => {
  const wrapper = (props = '') =>
    `<div className={active ? "pulse" : ""} onClick={() => reset(false)}><button ${props} onClick={() => reset(false)}>Copy</button></div>`;
  const examples: [string, boolean][] = [
    [wrapper('disabled={false}'), true],
    [wrapper('disabled={busy}'), false],
    [wrapper('aria-disabled={false}'), true],
    [wrapper('aria-disabled={busy}'), false],
    [wrapper('style={{display: "none"}}'), false],
    [wrapper('style={{visibility: "hidden"}}'), false],
    [`<fieldset disabled>${wrapper()}</fieldset>`, false],
    [`<fieldset disabled><legend>${wrapper()}</legend></fieldset>`, true],
    [`<fieldset disabled><legend>First</legend><legend>${wrapper()}</legend></fieldset>`, false],
    [`<fieldset disabled={false}>${wrapper()}</fieldset>`, true],
  ];
  const findings = checkTypedJsx([
    'import { useState } from "react";',
    'const [active, reset] = useState(false);',
    ...examples.map(([jsx]) => `${jsx};`),
  ]).filter(({ ruleId }) => ruleId === 'a11y-clickable-non-interactive');
  assert.deepEqual(
    findings.map(({ contextualReason }) => !!contextualReason),
    examples.map(([, contextual]) => contextual),
  );
});

test('a wrapper reset that also controls content or behavior stays actionable', () => {
  const setup = 'const [hint, setHint] = useState(true);';
  const wrapper =
    '<div className={hint ? "outline" : ""} onClick={() => setHint(false)}><Action onClick={() => setHint(false)} /></div>';
  const findings = checkTypedJsx([
    'import { useState } from "react";',
    `function Visual() { ${setup} return <Layer open={hint && index === 0}><Trigger asChild>${wrapper}</Trigger></Layer>; }`,
    `function Content() { ${setup} return <main>{hint && <Detail />}${wrapper}</main>; }`,
    `function Form() { ${setup} return <form onSubmit={() => save(hint)}>${wrapper}</form>; }`,
    `function Hidden() { ${setup} return hint ? ${wrapper} : null; }`,
    `function Effect() { ${setup} return <Layer open={hint && save()}><Trigger asChild>${wrapper}</Trigger></Layer>; }`,
    `function Independent() { ${setup} return <Layer open={hint}>${wrapper}</Layer>; }`,
  ]).filter(({ ruleId }) => ruleId === 'a11y-clickable-non-interactive');
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, !!contextualReason]),
    [
      [2, true],
      [3, false],
      [4, false],
      [5, false],
      [6, false],
      [7, false],
    ],
  );
});

test('invalid-aria flags unknown aria attributes with a suggestion', () => {
  const [finding] = check('<div aria-lable="Name" />');
  assert.equal(finding.ruleId, 'a11y-invalid-aria');
  assert.match(finding.message, /"aria-lable"/);
  assert.match(finding.message, /Did you mean "aria-label"\?/);
  assert.equal(check('<div aria-banana="x" />')[0].message.includes('Did you mean'), false);
});

test('invalid-aria flags a role with no valid token and suggests the nearest role', () => {
  const [finding] = check('<div role="buton" />');
  assert.equal(finding.ruleId, 'a11y-invalid-aria');
  assert.match(finding.message, /Did you mean "button"\?/);
  assertFlags('a11y-invalid-aria', ['<div role="widget" />', '<div role="foo bar" />']);
});

test('invalid-aria accepts the ARIA 1.3 image role and suggests landmark roles for element names', () => {
  assertSilent(['<span role="image" />']);
  const hintFor = (role: string) => /Did you mean "([^"]+)"/.exec(check(`<span role="${role}" />`)[0].message)?.[1];
  assert.equal(hintFor('text'), undefined);
  assert.equal(hintFor('nav'), 'navigation');
  assert.equal(hintFor('footer'), 'contentinfo');
});

test('invalid-aria accepts valid names, role fallbacks, DPUB and graphics roles, dynamic values and components', () => {
  assertSilent([
    '<div aria-label="x" aria-hidden="true" aria-labelledby="a" aria-describedby="b" aria-description="c" />',
    '<div role="button" />',
    '<div role="presentation" />',
    '<div role="none" />',
    '<div role="img" />',
    '<div role="doc-toc" />',
    '<div role="graphics-symbol" />',
    '<div role="widget button" />',
    '<div role="link foo" />',
    '<div role={role} />',
    '<div role="" />',
    '<Foo aria-banana="x" role="nope" />',
  ]);
});

test('missing-form-label flags unlabelled controls', () => {
  assertFlags('a11y-missing-form-label', [
    '<input type="text" />',
    '<input />',
    '<input placeholder="Name" />',
    '<input role="presentation" />',
    '<input role="none" />',
    '<select role="presentation" />',
    '<textarea role="none" tabIndex={-1} />',
    '<fieldset disabled><legend><input role="none" /></legend></fieldset>',
    '<select />',
    '<textarea />',
    '<div><label htmlFor="other">Other</label><input id="name" /></div>',
  ]);
});

test('missing-form-label says a placeholder is the only label instead of claiming nothing is announced', () => {
  const [placeholderOnly] = check('<input type="text" placeholder="Search" />');
  assert.match(placeholderOnly.message, /relies on its placeholder as its only label/);
  assert.doesNotMatch(placeholderOnly.message, /without saying what to enter/);
  assert.match(check('<input placeholder="" />')[0].message, /without saying what to enter/);
});

test('a dynamic label target cannot point to a control without an id', () => {
  assertFlags('a11y-missing-form-label', [
    '<div><label htmlFor={id}>Name</label><input id="name" /><input /></div>',
    '<div><label htmlFor={id}>Name</label><textarea /></div>',
  ]);
});

test('missing-form-label accepts names, wrapping labels, label for ids and uncertain cases', () => {
  assertSilent([
    '<input aria-label="Name" />',
    '<input aria-labelledby="name-label" />',
    '<input title="Name" />',
    '<label>Name <input /></label>',
    '<label><span>Name</span><div><input /></div></label>',
    '<div><label htmlFor="name">Name</label><input id="name" /></div>',
    '<div><input id="name" /><label htmlFor="name">Name</label></div>',
    '<div><label htmlFor={id}>Name</label><input id="other" /></div>',
    '<div><label htmlFor="name">Name</label><input id={id} /></div>',
    '<input {...props} />',
    '<Field><input /></Field>',
    '<input type="hidden" />',
    '<input type="file" hidden />',
    '<input type="text" aria-hidden="true" tabIndex={-1} />',
    '<input role="presentation" disabled />',
    '<input role="none" inert />',
    '<fieldset disabled><input role="none" /></fieldset>',
    '<slot><input /></slot>',
    '<input type="submit" />',
    '<input type="button" />',
    '<input type="reset" />',
    '<input type="image" alt="Go" />',
    '<input type={kind} />',
    '<Input />',
    '<input id="email" type="email" autoComplete="email" />',
  ]);
});

test('missing-form-label does not count a blank aria-label, title or aria-labelledby as a label', () => {
  assertFlags('a11y-missing-form-label', [
    '<input aria-label="" />',
    '<input aria-label="   " />',
    '<textarea aria-labelledby="" />',
    '<select title=" " />',
  ]);
  assertSilent(['<input aria-label={label} />', '<input aria-labelledby={labelId} />', '<input title={hint} />']);
  const document = (field: string) => `<html lang="en"><body><h2 id="heading">Name</h2>${field}</body></html>`;
  const labelFindings = (field: string) =>
    checkTemplateFile('page.html', document(field)).filter(({ ruleId }) => ruleId === 'a11y-missing-form-label');
  assert.equal(labelFindings('<input aria-labelledby="missing">').length, 1);
  assert.deepEqual(labelFindings('<input aria-labelledby="heading">'), []);
  assert.deepEqual(labelFindings('<input aria-labelledby="missing heading">'), []);
});

test('a complete static HTML page can prove a control with an ID has no label', () => {
  const page = (body: string) =>
    '<!doctype html><html lang="en"><head><title>Settings</title></head><body>\n' + body + '\n</body></html>';
  const labelFindings = (source: string) =>
    checkTemplateFile('settings.html', source).filter(({ ruleId }) => ruleId === 'a11y-missing-form-label');

  const fields = [
    '<input id="account" placeholder="Account number">',
    '<textarea id="comments" aria-label=" "></textarea>',
    '<label>Company <input id="company"></label>',
    '<h2 id="region-label">Region</h2><select id="region" aria-labelledby="region-label"></select>',
    '<input id="city" aria-label="City">',
    '<div hidden><input id="hidden"></div>',
    '<div aria-hidden="true"><input id="aria-hidden" tabindex="-1"></div>',
    '<input id="concealed" style="display: none">',
  ].join('\n');
  assert.deepEqual(
    labelFindings(page(fields)).map(({ line }) => line),
    [2, 3],
  );
  assert.deepEqual(labelFindings(page('<input id="postal"><label for="postal">Postal code</label>')), []);
  assert.deepEqual(labelFindings('<input id="imported-snippet">'), []);
  assert.deepEqual(labelFindings(page('<script src="field-labels.js"></script><input id="client-field">')), []);
});

test('Vue styles outside the template can override an inline hiding declaration', () => {
  const template = '<template><div style="display:none"><input></div></template>';
  const style = '<style scoped>div { display:block !important }</style>';
  const reports = (text: string) =>
    checkTemplateFile('Field.vue', text).filter(({ ruleId }) => ruleId === 'a11y-missing-form-label');
  assert.deepEqual(reports(template), []);
  assert.equal(reports(template + style).length, 1);
  assert.equal(reports(style + template).length, 1);
  assert.equal(reports(template + '<style src="./field.css"/>').length, 1);
  assert.deepEqual(reports(`<!-- ${style} -->${template}<!-- ${style} -->`), []);
  assert.deepEqual(reports(template.replace('<input>', `<!-- ${style} --><input>`)), []);
  assert.deepEqual(reports(`${template}<script setup>const example = '${style}'</script>`), []);
  assert.deepEqual(reports(`<docs>${style}</docs>${template}`), []);
});

test('a hidden ancestor does not depend on field IDs or unrelated labels', () => {
  const reports = (body: string) =>
    checkTemplateFile('settings.html', `<!doctype html><html lang="en"><body>${body}</body></html>`).filter(
      ({ ruleId }) => ruleId === 'a11y-missing-form-label',
    ).length;
  for (const label of ['', '<label for="other">Other</label><input id="other">']) {
    for (const field of ['<input>', '<input id="account">', '<select></select>', '<textarea></textarea>']) {
      assert.equal(reports(`${label}<div hidden>${field}</div>`), 0);
      assert.equal(reports(`${label}<div aria-hidden="true">${field}</div>`), 1);
      assert.equal(reports(`${label}<div>${field}</div>`), 1);
    }
  }
  assert.equal(reports('<style>[hidden] {display:block}</style><input hidden>'), 1);
  const revealed = checkTemplateFile(
    'form.html',
    '<style>[hidden] {display:block}</style><div hidden><input type="image" hidden></div>',
  );
  assert.ok(revealed.some(({ ruleId }) => ruleId === 'a11y-img-missing-alt'));
  assert.equal(reports('<div hidden="until-found"><input></div>'), 1);
  assert.equal(reports('<p id="a&amp;b"></p><div hidden><input></div>'), 0);
  assert.equal(reports('<p id="a&amp;b"></p><div><input></div>'), 1);
  assert.equal(reports('<div hidden style="color:red"><input></div>'), 0);
  assert.equal(reports('<div hidden style="display:block"><input></div>'), 1);
  assert.equal(reports('<div style="display:none"><input></div>'), 0);
  assert.equal(reports('<div style="display:none !important;display:block"><input id="email"></div>'), 0);
  assert.equal(reports('<div style="display:none;display:block"><input></div>'), 1);
  assert.equal(reports('<div style="visibility:hidden"><input style="visibility:visible"></div>'), 1);
  assert.equal(reports('<link rel="icon&amp;other"><div style="display:none"><input></div>'), 0);
  assert.equal(reports('<link rel="style&#115;heet"><div style="display:none"><input></div>'), 1);
  assert.equal(reports('<style>div {display:block !important}</style><div style="display:none"><input></div>'), 1);
  assert.equal(reports('<script src="toggle.js"></script><div hidden><input></div>'), 1);
});

test('complete documents recognize hidden and encoded controls inside SVG and HTML', () => {
  const page = (body: string) => '<!doctype html><html lang="en"><body>' + body + '</body></html>';
  const fields = [
    '<svg display="none"><foreignObject><input id="hidden-svg"></foreignObject></svg>',
    '<svg><foreignObject><div display="none"><input id="visible-svg"></div></foreignObject></svg>',
    '<input id="hidden-type" type="hidd&#101;n">',
    '<input id="visible-type" type="t&#101;xt">',
  ].join('\n');
  const findings = checkTemplateFile('settings.html', page(fields));
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'a11y-missing-form-label').map(({ line }) => line),
    [2, 4],
  );
});

test('a malformed label can still wrap its control under HTML end-tag rules', () => {
  const page = (body: string) => '<!doctype html><html lang="en"><body>' + body + '</body></html>';
  const fields = [
    '<label>Name<div></label><input id="wrapped"></div></label>',
    '<label>Name</label><input id="unlabelled">',
    '<label>Name<span></label><input id="also-unlabelled">',
  ].join('\n');
  const findings = checkTemplateFile('settings.html', page(fields));
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === 'a11y-missing-form-label').map(({ line }) => line),
    [2, 3],
  );
});

test('Thymeleaf fragment directives can supply labels for complete documents', () => {
  const findings = (directive: string) =>
    checkTemplateFile(
      'settings.html',
      `<!doctype html><html lang="en"><body><div ${directive}></div><input id="account"></body></html>`,
    ).filter(({ ruleId }) => ruleId === 'a11y-missing-form-label');
  for (const directive of ['th:replace', 'data-th-replace', 'th:insert', 'data-th-insert', 'th:include'])
    assert.deepEqual(findings(`${directive}="~{labels :: account}"`), [], directive);
  assert.equal(findings('data-fragment="labels :: account"').length, 1);
});

test('html-missing-lang flags a missing or empty lang', () => {
  assertFlags('a11y-html-missing-lang', ['<html><body /></html>', '<html lang="" />']);
  assertSilent(['<html lang="en" />', '<html lang={locale} />', '<html {...props} />', '<Html />']);
});

test('iframe-missing-title flags an iframe without a name', () => {
  assertFlags('a11y-iframe-missing-title', [
    '<iframe src="/x" />',
    '<iframe title="" />',
    '<iframe title={" "} />',
    '<iframe title={null} />',
  ]);
  assertSilent([
    '<iframe title="Map" />',
    '<iframe title={name} />',
    '<iframe aria-label="Map" />',
    '<iframe title="" aria-label="Map" />',
    '<iframe aria-labelledby="map" />',
    '<iframe aria-hidden="true" />',
    '<iframe {...props} />',
  ]);
});

test('controls, images and frames hidden by their own markup need no name in components', () => {
  assertSilent([
    '<input ref={input} type="file" style={{ display: \'none\' }} onChange={pick} />',
    '<input type="text" name="website" style={{ display: \'none\' }} tabIndex={-1} />',
    '<div style={{ display: \'none\' }}><input type="text" /></div>',
    '<noscript><iframe src="https://www.googletagmanager.com/ns.html?id=GTM-X" height="0" width="0" style={{ display: \'none\', visibility: \'hidden\' }} /></noscript>',
    '<iframe src="/silent-renew" hidden />',
    '<img src="/pixel.gif" style={{ display: \'none\' }} />',
  ]);
  assertFlags('a11y-iframe-missing-title', ['<iframe src="/x" style={{ display: \'block\' }} />']);
  assertFlags('a11y-missing-form-label', [
    '<input type="file" className="sr-only" />',
    "<input type=\"text\" style={{ display: shown ? 'block' : 'none' }} />",
  ]);
  for (const source of [
    '<template><input ref="file" type="file" style="display: none"></template>',
    '<template><iframe src="/silent" style="display:none"></iframe></template>',
  ])
    assert.deepEqual(checkTemplateFile('Upload.vue', source), [], source);
});

test('iframe-missing-title skips frames hidden by literal inline CSS', () => {
  const source = [
    '<!doctype html><html lang="en"><body>',
    '<noscript><iframe width="0" height="0" style="display: none; visibility: hidden"></iframe></noscript>',
    '<iframe style="color: red; VISIBILITY: hidden"></iframe>',
    '<iframe width="0" height="0" tabindex="-1"></iframe>',
    '<iframe style="display: none; display: block"></iframe>',
    '<iframe style="visibility: hidden; all: initial"></iframe>',
    '<iframe style="--iframe-display: none"></iframe>',
    '<iframe style="display: none; display: block !important"></iframe>',
    '</body></html>',
  ].join('\n');
  const frames = checkTemplateFile('frames.html', source).filter(
    ({ ruleId }) => ruleId === 'a11y-iframe-missing-title',
  );
  assert.deepEqual(
    frames.map(({ line }) => line),
    [4, 5, 6, 7, 8],
  );
});

test('iframe-missing-title honors direct display hiding and priorities in static HTML', () => {
  const source = [
    '<!doctype html><html lang="en"><body>',
    '<iframe style="display: none"></iframe>',
    '<iframe style="display: none !important; display: block"></iframe>',
    '<iframe style="display: none !important; display: block !important"></iframe>',
    '<iframe style="display: none !important; all: initial !important"></iframe>',
    '<iframe style="visibility: collapse"></iframe>',
    '<iframe style="visibility: hidden; visibility: typo"></iframe>',
    '<iframe style="display: none; all: typo"></iframe>',
    '</body></html>',
  ].join('\n');
  const frames = checkTemplateFile('frames.html', source).filter(
    ({ ruleId }) => ruleId === 'a11y-iframe-missing-title',
  );
  assert.deepEqual(
    frames.map(({ line }) => line),
    [4, 5],
  );
});

test('iframe-missing-title keeps findings when stylesheet priority can override normal inline hiding', () => {
  const source = [
    '<!doctype html><html lang="en"><head><style>iframe { display: block !important }</style></head><body>',
    '<iframe style="display: none"></iframe>',
    '<iframe style="display: none !important"></iframe>',
    '</body></html>',
  ].join('\n');
  const frames = checkTemplateFile('frames.html', source).filter(
    ({ ruleId }) => ruleId === 'a11y-iframe-missing-title',
  );
  assert.deepEqual(
    frames.map(({ line }) => line),
    [2],
  );
});

test('a dynamic link relation can load a stylesheet that overrides normal inline hiding', () => {
  const frames = (relation: string) => {
    const source = [
      `<link href="frames.css" ${relation}>`,
      '<iframe style="display:none"></iframe>',
      '<iframe style="display:none !important"></iframe>',
    ].join('\n');
    return checkTemplateFile('frames.component.html', source)
      .filter(({ ruleId }) => ruleId === 'a11y-iframe-missing-title')
      .map(({ line }) => line);
  };
  assert.deepEqual(frames('[rel]="relation"'), [2]);
  assert.deepEqual(frames('rel="{{ relation }}"'), [2]);
  assert.deepEqual(frames('rel="preload"'), []);
  assert.deepEqual(frames(''), []);
});

test('the JSX analyzer distinguishes the global undefined from a local binding', () => {
  const findings = checkTypedJsx([
    'export const globalImage = <img alt={undefined} />;',
    'export const globalFrame = <iframe title={undefined} />;',
    'export function localImage(undefined: string) { return <img alt={undefined} />; }',
    'export const label = <img aria-label={undefined} />;',
    'export const hidden = <button hidden={undefined} />;',
    'export function localLabel(undefined: string) { return <img aria-label={undefined} />; }',
    'export function localHidden(undefined: boolean) { return <button hidden={undefined} />; }',
  ]);
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['a11y-img-missing-alt', 1],
      ['a11y-iframe-missing-title', 2],
      ['a11y-img-missing-alt', 4],
      ['a11y-button-missing-name', 5],
    ],
  );
});

test('null JSX values omit native booleans and name attributes without discarding ARIA tokens', () => {
  assertFlags('a11y-img-missing-alt', ['<img hidden={null} aria-label={null} />', '<img aria-labelledby={null} />']);
  assertSilent(['<img hidden />', '<img hidden={true} />', '<img aria-label={false} />']);
});

test('positive-tabindex flags static values above zero', () => {
  assertFlags('a11y-positive-tabindex', [
    '<div tabIndex={1} />',
    '<div tabIndex={+1} />',
    '<div tabIndex="3" />',
    '<button type="button" tabIndex={10}>Save</button>',
  ]);
  assertSilent(['<div tabIndex={0} />', '<div tabIndex={-1} />', '<div tabIndex={order} />', '<Item tabIndex={2} />']);
});

test('viewport-zoom-disabled flags blocked or tightly limited zoom', () => {
  assertFlags('a11y-viewport-zoom-disabled', [
    '<meta name="viewport" content="width=device-width, user-scalable=no" />',
    '<meta name="viewport" content="width=device-width,user-scalable=0" />',
    '<meta name="viewport" content="width=device-width; maximum-scale=1" />',
    '<meta name="viewport" content="width=device-width, initial-scale=1, maximum-scale=1.0" />',
    '<meta name="viewport" content="user-scalable = no" />',
  ]);
  assertSilent([
    '<meta name="viewport" content="width=device-width, initial-scale=1" />',
    '<meta name="viewport" content="width=device-width, user-scalable=yes, maximum-scale=5" />',
    '<meta name="viewport" content="width=device-width, maximum-scale=2" />',
    '<meta name="viewport" content={content} />',
    '<meta name="description" content="user-scalable=no" />',
  ]);
});

function fixFixture(context: TestContext, source: string, fileName: string) {
  const directory = tempDirectory(context, 'loadwise-a11y-');
  const file = path.join(directory, fileName);
  fs.writeFileSync(file, source);
  const finding: Finding = { file, line: 2, column: 3, ruleId: 'a11y-button-missing-type', message: '' };
  const load = createFileCache();
  const build = buttonFixes['a11y-button-missing-type'];
  return build({ finding, load, text: load(file)?.text });
}

test('button type fix inserts type="button" after the tag name in a tsx file', (context) => {
  const source = 'const a = (\n  <button onClick={save}>Save</button>\n);\n';
  const result = fixFixture(context, source, 'view.tsx');
  assert.ok(result?.edits);
  const [edit] = result.edits;
  assert.equal(
    source.slice(0, edit.start) + edit.text + source.slice(edit.end),
    source.replace('<button', '<button type="button"'),
  );
  assert.equal(result.requiresReview, true);
  assert.match(result.note ?? '', /type="submit"/);
});

test('button type fix works on html text and rejects a position that is not a button', (context) => {
  const html = '<form>\n  <button class="go">Go</button>\n</form>\n';
  const result = fixFixture(context, html, 'page.html');
  assert.equal(result?.edits?.[0].text, ' type="button"');
  assert.equal(fixFixture(context, '<form>\n  <buttonish>Go</buttonish>\n</form>\n', 'page.html'), undefined);
  assert.equal(fixFixture(context, '<form>\n  <a>Go</a>\n</form>\n', 'page.html'), undefined);
});

test('missing button type preserves case for HTML while respecting JSX component names', (context) => {
  const source = '<form>\n  <BuTtOn onclick="save()">Save</BuTtOn>\n</form>';
  const original = checkTemplateFile('form.html', source);
  assert.deepEqual(
    original.map(({ ruleId, line, column }) => [ruleId, line, column]),
    [['a11y-button-missing-type', 2, 3]],
  );
  const fix = fixFixture(context, source, 'form.html');
  assert.equal(fix?.requiresReview, true);
  const edit = fix?.edits?.[0];
  assert.ok(edit);
  const changed = source.slice(0, edit.start) + edit.text + source.slice(edit.end);
  assert.match(changed, /<BuTtOn type="button"/);
  assert.deepEqual(
    checkTemplateFile('form.html', changed).filter(({ ruleId }) => ruleId === 'a11y-button-missing-type'),
    [],
  );
  assert.equal(fixFixture(context, source, 'form.tsx'), undefined);
  assert.equal(fixFixture(context, source.replaceAll('BuTtOn', 'BUTTONISH'), 'form.html'), undefined);
});

test('aria-hidden-focus locates exposed native keyboard stops inside hidden subtrees', () => {
  const target = 'a11y-aria-hidden-focus';
  const samples = [
    ['<div aria-hidden="true" tabIndex={0}>Widget</div>', 1, 15],
    ['<button type="button" aria-hidden="true">Close</button>', 1, 15],
    ['<section aria-hidden="true">\n  <a href="/help">Help</a></section>', 2, 3],
    ['<div aria-hidden={true}><div aria-hidden="false">\n    <input aria-label="Name" /></div></div>', 2, 5],
  ] as const;
  for (const [sample, expectedLine, expectedColumn] of samples)
    assert.deepEqual(
      check(sample).map(({ ruleId, line, column }) => [ruleId, line, column]),
      [[target, expectedLine, expectedColumn]],
    );
  for (const control of [
    '<div tabIndex={-1}>Widget</div>',
    '<div tabIndex={value}>Widget</div>',
    '<div>Widget</div>',
    '<button disabled>Save</button>',
    '<button tabIndex={-1}>Save</button>',
    '<a>Help</a>',
    '<input type="hidden" />',
    '<span>Decoration</span>',
    '<button popover="auto">Help</button>',
    '<div popover><button>Help</button></div>',
    '<datalist><button>Help</button></datalist>',
    '<div inert><button>Save</button></div>',
    '<div hidden><button>Save</button></div>',
    '<fieldset disabled><button>Save</button></fieldset>',
    '<button disabled={pending}>Save</button>',
    '<button {...props}>Save</button>',
    '<a href={url}>Help</a>',
    '<Widget><button>Save</button></Widget>',
  ])
    assert.ok(!ruleIds('<div aria-hidden="true">' + control + '</div>').includes(target), control);
  assert.ok(!ruleIds('<button aria-hidden={state}>Save</button>').includes(target));
});

test('hidden focus includes first summaries, media controls, image maps and editing hosts', () => {
  const target = 'a11y-aria-hidden-focus';
  const count = (source: string) =>
    ruleIds(`<section aria-hidden="true">${source}</section>`).filter((rule) => rule === target).length;
  for (const source of [
    '<details><summary>More</summary><summary>Other</summary><button>Hidden</button></details>',
    '<details open><summary>More</summary><summary>Other</summary></details>',
    '<fieldset disabled><legend><button>First</button></legend><legend><button>Other</button></legend></fieldset>',
    '<map name="rooms"><area href="/rooms" alt="Rooms" /></map>',
    '<video controls />',
    '<audio controls />',
    '<div contentEditable><span contentEditable>Nested</span></div>',
    '<p contentEditable="plaintext-only" />',
  ])
    assert.equal(count(source), 1, source);
  for (const source of [
    '<summary>Orphan</summary>',
    '<details inert><summary>More</summary></details>',
    '<video controls={enabled} />',
    '<audio controls tabIndex={-1} />',
    '<area />',
    '<div contentEditable="false" />',
    '<p contentEditable={enabled} />',
  ])
    assert.equal(count(source), 0, source);
});

test('an explicit tab stop applies to other rendered intrinsic tags', () => {
  assertFlags('a11y-aria-hidden-focus', [
    '<svg aria-hidden tabIndex={0} />',
    '<table aria-hidden tabIndex={0} />',
    '<form aria-hidden tabIndex={0} />',
    '<figure aria-hidden tabIndex={0} />',
  ]);
  assertSilent([
    '<input type="hidden" aria-hidden tabIndex={0} />',
    '<button disabled aria-hidden tabIndex={0}>Save</button>',
    '<track aria-hidden tabIndex={0} />',
    '<table aria-hidden tabIndex={-1} />',
    '<Form aria-hidden tabIndex={0} />',
  ]);
});

test('canvas only acts as a known tab stop with an explicit nonnegative tabindex', () => {
  const focusRule = 'a11y-aria-hidden-focus';
  const source = [
    '<section aria-hidden="true">',
    '  <canvas tabindex="0"></canvas>',
    '  <canvas tabindex="-1"></canvas>',
    '  <canvas></canvas>',
    '  <canvas tabindex="0" inert></canvas>',
    '  <chart-canvas tabindex="0"></chart-canvas>',
    '  <button>Close</button>',
    '</section>',
    '<canvas tabindex="0"></canvas>',
  ].join('\n');
  const findings = checkTemplateFile('charts.html', source).filter(({ ruleId }) => ruleId === focusRule);
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [2, 3],
      [7, 3],
    ],
  );
  assertFlags(focusRule, ['<canvas aria-hidden={true} tabIndex={0} />']);
  assertSilent(['<canvas aria-hidden={true} tabIndex={value} />', '<Canvas aria-hidden={true} tabIndex={0} />']);
});

test('hidden canvas focus recognizes signed zero and markup character references', () => {
  const source =
    '<section aria-hidden="true"><canvas tabindex="-0"></canvas><canvas tabindex="&#x30;"></canvas><canvas tabindex="&#45;0"></canvas><canvas tabindex="&#45;1"></canvas><canvas tabindex="&amp;#48;"></canvas></section>';
  const findings = checkTemplateFile('charts.html', source);
  assert.equal(findings.filter(({ ruleId }) => ruleId === 'a11y-aria-hidden-focus').length, 3);
  assertFlags('a11y-aria-hidden-focus', [
    '<canvas aria-hidden tabIndex={-0} />',
    '<canvas aria-hidden tabIndex="&#48;" />',
  ]);
  assertSilent(['<canvas aria-hidden tabIndex={"&#48;"} />']);
});
test('image-map alt applies to links and image submit alt identifies its action', () => {
  for (const markup of [
    '<area shape="rect" coords="1,2,3,4" />',
    '<area href="/rooms" alt="Rooms" />',
    '<input type="image" alt="Search" />',
    '<input type="image" alt="" aria-label="Search" />',
    '<input type="image" alt={action} />',
    '<img alt="" />',
  ])
    assert.ok(!ruleIds(markup).includes('a11y-img-missing-alt'), markup);
  for (const markup of [
    '<input type="image" />',
    '<input type="image" alt="" />',
    '<input type="image" alt="   " />',
  ]) {
    const [finding] = check(markup);
    assert.equal(finding.ruleId, 'a11y-img-missing-alt');
    assert.match(finding.message, /action.*Search/);
    assert.doesNotMatch(finding.message, /decorative|alt=""/);
  }
});

test('custom button diagnostics identify missing focus and keyboard activation independently', () => {
  const focused = check('<div role="button" tabIndex={0} onClick={go} />')[0];
  assert.match(focused.message, /keyboard activation handler/);
  assert.doesNotMatch(focused.message, /Tab stop/);
  const keyboard = check('<div role="button" onKeyDown={key} onClick={go} />')[0];
  assert.match(keyboard.message, /Tab stop/);
  assert.doesNotMatch(keyboard.message, /keyboard activation handler/);
  const neither = check('<div role="button" onClick={go} />')[0];
  assert.deepEqual([neither.ruleId, neither.line, neither.column], ['a11y-clickable-non-interactive', 1, 15]);
  assert.match(neither.message, /Tab stop and a keyboard activation handler/);
});

test('custom JSX buttons require an active keyboard handler', () => {
  const findings = checkTypedJsx([
    'declare function openSettings(): void;',
    'declare function handleKey(): void;',
    'export const noKey = <div role="button" tabIndex={0} onClick={openSettings} onKeyDown={undefined}>Settings</div>;',
    'export const nullKey = <div role="button" tabIndex={0} onClick={openSettings} onKeyUp={null}>Settings</div>;',
    'export const emptyKey = <div role="button" tabIndex={0} onClick={openSettings} onKeyPress={() => {}}>Settings</div>;',
    'export const activeKey = <div role="button" tabIndex={0} onClick={openSettings} onKeyDown={event => { if (event.key === "Enter" || event.key === " ") openSettings(); }}>Settings</div>;',
    'export const unknownKey = <div role="button" tabIndex={0} onClick={openSettings} onKeyUp={handleKey}>Settings</div>;',
    'export const parameterKey = <div role="button" tabIndex={0} onClick={openSettings} onKeyDown={({ action = openSettings() }) => {}}>Settings</div>;',
    'export function localKey(undefined: () => void) { return <div role="button" tabIndex={0} onClick={openSettings} onKeyDown={undefined}>Settings</div>; }',
    'export const native = <button type="button" onClick={openSettings} onKeyDown={undefined}>Settings</button>;',
  ]);
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [3, 4, 5].map((line) => ['a11y-clickable-non-interactive', line]),
  );
});

test('a conditional keyboard handler must do more than cancel the event', () => {
  const button = (body: string) =>
    `<div role="button" tabIndex={0} onClick={activate} onKeyDown={event => { ${body} }} />;`;
  const findings = checkTypedJsx([
    'declare function activate(): boolean;',
    button('if (event.key === "Enter") event.preventDefault();'),
    button('if (event.key !== " ") { return; } else { event.stopPropagation(); }'),
    button('if (event.key === "Enter" || event.key === " ") { event.preventDefault(); activate(); }'),
    button('if (event.key !== "Enter") return; activate();'),
    button('if (activate()) event.preventDefault();'),
  ]);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [2, 3],
  );
});

test('custom JSX buttons need more than a no-op keyboard handler and support capture', () => {
  const findings = checkTypedJsx([
    'declare function activate(): void;',
    'const literal = <div role="button" tabIndex={0} onClick={activate} onKeyDown={() => undefined} />;',
    'const voidZero = <div role="button" tabIndex={0} onClick={activate} onKeyDown={() => void 0} />;',
    'const stop = <div role="button" tabIndex={0} onClick={activate} onKeyDown={event => event.stopPropagation()} />;',
    'const prevent = <div role="button" tabIndex={0} onClick={activate} onKeyUp={event => { event.preventDefault(); }} />;',
    'const emptyCapture = <div role="button" tabIndex={0} onClick={activate} onKeyDownCapture={() => {}} />;',
    'const capture = <div role="button" tabIndex={0} onClick={activate} onKeyDown={undefined} onKeyDownCapture={activate} />;',
    'const effectInVoid = <div role="button" tabIndex={0} onClick={activate} onKeyDown={() => void activate()} />;',
    'const effectInArgument = <div role="button" tabIndex={0} onClick={activate} onKeyDown={event => event.stopPropagation(activate())} />;',
    'declare const other: { preventDefault: () => void };',
    'const differentReceiver = <div role="button" tabIndex={0} onClick={activate} onKeyDown={event => other.preventDefault()} />;',
    'const ignored = <div onClick={activate} onKeyDown={event => event.stopPropagation(false)} />;',
    'const cancelled = <div onClick={activate} onKeyDown={event => event.preventDefault("Enter", 0)} />;',
    'const immediate = <div onClick={activate} onKeyDown={event => event.nativeEvent.stopImmediatePropagation()} />;',
    'const direct = <div onClick={activate} onKeyDown={event => event.stopImmediatePropagation()} />;',
    'const work = <div onClick={activate} onKeyDown={event => event.nativeEvent.stopImmediatePropagation(false, activate())} />;',
    'const unrelated = <div onClick={activate} onKeyDown={event => other.stopImmediatePropagation()} />;',
  ]);
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [2, 3, 4, 5, 6, 12, 13, 14, 15].map((line) => ['a11y-clickable-non-interactive', line]),
  );
});
test('iframe-missing-title skips hidden noscript tracking iframes while flagging visible noscript fallback iframes', () => {
  const source = [
    '<!doctype html><html lang="en"><head><script>window.x = 1;</script></head><body>',
    '<noscript><iframe src="https://example.com/ns.html" height="0" width="0" style="display: none; visibility: hidden"></iframe></noscript>',
    '<noscript><iframe src="https://example.com/fallback"></iframe></noscript>',
    '</body></html>',
  ].join('\n');
  const frames = checkTemplateFile('index.html', source).filter(({ ruleId }) => ruleId === 'a11y-iframe-missing-title');
  assert.deepEqual(
    frames.map(({ line }) => line),
    [3],
  );
});

test('the JSX analyzer skips test files while still flagging production components', () => {
  withProgram(
    '',
    {
      'apps/web/components/dialog/__tests__/EditLocationDialog.test.tsx':
        'export const MockSelect = () => <select><option value="a">A</option></select>;',
      'apps/web/components/dialog/EditLocationDialog.tsx':
        'export const LocationSelect = () => <select><option value="a">A</option></select>;',
    },
    (program) => {
      const testFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('EditLocationDialog.test.tsx'));
      const prodFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('EditLocationDialog.tsx'));
      assert.ok(testFile && prodFile);
      assert.deepEqual(analyzeFile(program, testFile), []);
      assert.deepEqual(
        analyzeFile(program, prodFile).map(({ ruleId }) => ruleId),
        ['a11y-missing-form-label'],
      );
    },
    { jsx: ts.JsxEmit.Preserve },
  );
});

test('the JSX analyzer reads JSX kept in JavaScript files', () => {
  const component = 'export function App() { return <div><img src="/a.png" /></div>; }';
  withProgram(
    '',
    { 'src/App.js': component, 'src/App.mjs': component, 'src/plain.js': 'export const tag = "<img>";' },
    (program) => {
      const findingsIn = (name: string): string[] => {
        const sourceFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith(name));
        assert.ok(sourceFile, name);
        return analyzeFile(program, sourceFile).map(({ ruleId }) => ruleId);
      };
      assert.deepEqual(findingsIn('src/App.js'), ['a11y-img-missing-alt']);
      assert.deepEqual(findingsIn('src/App.mjs'), ['a11y-img-missing-alt']);
      assert.deepEqual(findingsIn('src/plain.js'), []);
    },
    { jsx: ts.JsxEmit.Preserve },
  );
});

test('iframe names are unnecessary when complete static HTML proves the frame is hidden', () => {
  const source = [
    '<!doctype html><html lang="en"><head><title>Reports</title></head><body>',
    '<iframe src="/tracker" hidden></iframe>',
    '<section hidden><iframe src="/tracker"></iframe></section>',
    '<section aria-hidden="true"><iframe src="/tracker" aria-hidden="false"></iframe><button>Close</button></section>',
    '<iframe src="/report" hidden style="display: block"></iframe>',
    '<iframe src="/report" hidden="until-found"></iframe>',
    '<iframe src="/report" width="0" height="0"></iframe>',
    '<iframe src="/report" title="Report"></iframe>',
    '<section aria-hidden="false"><iframe src="/report"></iframe></section>',
    '<iframe src="/report" hidden="until&#45;found"></iframe>',
    '</body></html>',
  ];
  const findings = checkTemplateFile('reports.html', source.join('\n'));
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [['a11y-aria-hidden-focus', 4], ...[5, 6, 7, 9, 10].map((line) => ['a11y-iframe-missing-title', line])],
  );

  const stylesheet = [...source];
  stylesheet[0] = stylesheet[0].replace('</head>', '<style>[hidden] { display: block; }</style></head>');
  const possiblyVisible = checkTemplateFile('styled.html', stylesheet.join('\n'));
  assert.ok(possiblyVisible.some(({ ruleId, line }) => ruleId === 'a11y-iframe-missing-title' && line === 2));
  assertFlags('a11y-iframe-missing-title', ['<div aria-hidden="true"><Portal><iframe src="/report" /></Portal></div>']);
});
