import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { jsxDocument } from '../../lib/accessibility/jsx-elements.js';
import { attributeNamed } from '../../lib/accessibility/markup.js';
import { checkMarkup } from '../../lib/accessibility/rules.js';
import { templateDocument } from '../../lib/accessibility/template-elements.js';
import { checkTemplateFile } from './check-template-file.js';

const missingChecked = 'a11y-aria-role-missing-checked';
const placeholderLink = 'a11y-placeholder-link-action';

function htmlFindings(source: string, rule: string) {
  return checkTemplateFile('page.html', source).filter(({ ruleId }) => ruleId === rule);
}

// The parse an inline `@Component({ template })` string gets, without the TypeScript program around it.
function angularFindings(source: string, rule: string) {
  return checkMarkup(templateDocument('app.component.ts', source, 'angular')).filter(({ ruleId }) => ruleId === rule);
}

function angularExternalFindings(source: string, rule: string) {
  return checkTemplateFile('app.component.html', source).filter(({ ruleId }) => ruleId === rule);
}

function svelteFindings(source: string, rule: string) {
  return checkTemplateFile('Page.svelte', source).filter(({ ruleId }) => ruleId === rule);
}

function jsxFindings(source: string, rule: string) {
  const file = 'App.tsx';
  return checkMarkup(jsxDocument(ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true), file)).filter(
    ({ ruleId }) => ruleId === rule,
  );
}

test('native onclick handlers that are empty or only stop propagation do not make an element clickable', () => {
  const clickable = 'a11y-clickable-non-interactive';
  for (const source of [
    '<div class="modal" onclick="event.stopPropagation()">Panel</div>',
    '<div class="tap" onclick="">Tap</div>',
  ])
    assert.deepEqual(htmlFindings(source, clickable), [], source);
  assert.equal(htmlFindings('<div class="card" onclick="open()">Card</div>', clickable).length, 1);
  assert.deepEqual(htmlFindings('<section hidden><div onclick="open()">Card</div></section>', clickable), []);
  assert.deepEqual(htmlFindings('<div aria-hidden="true"><span onclick="open()">Card</span></div>', clickable), []);
});

test('explicit checkbox and switch roles need a checked state on custom widgets', () => {
  for (const role of ['checkbox', 'switch']) {
    const [finding] = htmlFindings(`<div role="${role}" tabindex="0" aria-label="Select"></div>`, missingChecked);
    assert.match(finding?.message ?? '', new RegExp(role));
    assert.equal(htmlFindings(`<div role="${role}" aria-checked=""></div>`, missingChecked).length, 1);
    assert.equal(htmlFindings(`<div role="${role}" aria-checked="   "></div>`, missingChecked).length, 1);
    for (const source of [
      `<div role="${role}" aria-checked="false"></div>`,
      `<input type="checkbox" role="${role}">`,
      `<div role="button ${role}"></div>`,
    ])
      assert.deepEqual(htmlFindings(source, missingChecked), [], source);
  }
  assert.equal(htmlFindings('<div role="unrecognized switch"></div>', missingChecked).length, 1);

  const jsx = `const view = <main>
    <div role="checkbox" />
    <div role="switch" aria-checked={checked} />
    <div role="switch" aria-checked={false} />
    <div role="checkbox" {...props} />
    <input type={kind} role="checkbox" />
    <Widget role="checkbox" />
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingChecked).map(({ line }) => line),
    [2],
  );
});

test('native and custom radios expose the checked state of each option', () => {
  const [finding] = htmlFindings(
    '<div role="radiogroup" aria-label="Billing"><button type="button" role="radio">Monthly</button></div>',
    missingChecked,
  );
  assert.match(finding?.message ?? '', /radio.*aria-checked.*native radio/);

  for (const source of [
    '<label><input type="radio" name="period" value="monthly" role="radio">Monthly</label>',
    '<input type="r&#97;dio" role="radio">',
    '<button type="button" role="radio" aria-checked="false">Monthly</button>',
    '<button type="button" role="button radio">Monthly</button>',
  ])
    assert.deepEqual(htmlFindings(source, missingChecked), [], source);
  assert.equal(htmlFindings('<button role="radio" aria-checked=" ">Monthly</button>', missingChecked).length, 1);

  const jsx = `const options = <div role="radiogroup" aria-label="Billing">
    <button type="button" role="radio">Monthly</button>
    <button type="button" role="radio" aria-checked={selectedPeriod === "annual"}>Annual</button>
    <button type="button" role="radio" {...props}>Custom</button>
    <input type={controlType} role="radio" />
  </div>;`;
  assert.deepEqual(
    jsxFindings(jsx, missingChecked).map(({ line }) => line),
    [2],
  );
});

test('hidden radios, checkboxes, and switches do not need an exposed checked state', () => {
  for (const role of ['radio', 'checkbox', 'switch']) {
    for (const source of [
      `<button type="button" role="${role}" hidden>Monthly</button>`,
      `<div hidden><button type="button" role="${role}">Monthly</button></div>`,
      `<div aria-hidden="true"><div><button type="button" role="${role}">Monthly</button></div></div>`,
      `<div inert><button type="button" role="${role}">Monthly</button></div>`,
    ])
      assert.deepEqual(htmlFindings(source, missingChecked), [], source);

    const visible = `<div aria-hidden="false"><button type="button" role="${role}">Monthly</button></div>`;
    assert.equal(htmlFindings(visible, missingChecked).length, 1, visible);
  }
});

test('anchors with click actions and unusable destinations are reviewed as actions', () => {
  for (const source of [
    '<a onclick="show()">Open dialog</a>',
    '<a href="" onclick="show()">Open dialog</a>',
    '<a href="javascript:void(0)" onclick="show()">Open dialog</a>',
    '<a href="JaVaScRiPt:    ;" onclick="show()">Open dialog</a>',
    '<a href="javascript:  void  (  0  )  ;" onclick="show()">Open dialog</a>',
    '<a href="#" role="button" onclick="show()">Open dialog</a>',
    '<a xlink:href="/help" onclick="show()">Open dialog</a>',
    '<svg><a href="" xlink:href="/help" onclick="show()">Open dialog</a></svg>',
    '<svg><foreignObject><a xlink:href="/help" onclick="show()">Open dialog</a></foreignObject></svg>',
  ])
    assert.equal(htmlFindings(source, placeholderLink).length, 1, source);

  for (const source of [
    '<a href="#">Back to top</a>',
    '<a href="#" onclick="track()">Back to top</a>',
    '<a href="#details" onclick="track()">Details</a>',
    '<a href="javascript:  void  (  1  )  ;" onclick="track()">Other script</a>',
    '<a href="#/settings" onclick="track()">Settings</a>',
    '<a href="" download onclick="save()">Save</a>',
    '<a routerLink="/settings" onclick="track()">Settings</a>',
    '<div hidden><a onclick="show()">Open dialog</a></div>',
    '<iframe><a onclick="show()">Open dialog</a></iframe>',
    '<a href="{{ destination }}" onclick="show()">Open dialog</a>',
    '<button onclick="show()">Open dialog</button>',
    '<svg><a xlink:href="/help" onclick="track()">Help</a></svg>',
  ])
    assert.deepEqual(htmlFindings(source, placeholderLink), [], source);

  const jsx = `const view = <main>
    <a onClick={show}>Open dialog</a>
    <a href={destination} onClick={show}>Open dialog</a>
    <a onClick={show} {...props}>Open dialog</a>
    <a onClick={() => {}}>Open dialog</a>
    <Link onClick={show}>Open dialog</Link>
    <a onClick={null}>Label</a>
    <a onClick={void 0}>Label</a>
    <svg><a xlinkHref="/help" onClick={track}>Help</a></svg>
    <svg><a xlinkHref={link} onClick={track}>Help</a></svg>
  </main>;`;
  assert.deepEqual(
    jsxFindings(jsx, placeholderLink).map(({ line }) => line),
    [2],
  );
});

test('router directives that render a destination count as one for placeholder links', () => {
  for (const source of [
    '<a uiSref="orders.detail" (click)="track()">Order</a>',
    '<a [uiSref]="state" (click)="track()">Order</a>',
    '<a ngbNavLink (click)="select()">Tab</a>',
  ]) {
    assert.deepEqual(angularFindings(source, placeholderLink), [], source);
    assert.deepEqual(angularExternalFindings(source, placeholderLink), [], source);
  }
  for (const source of [
    '<a ui-sref="home" onclick="track()">Home</a>',
    '<a uiSref="home" onclick="track()">Home</a>',
    '<a ngbNavLink onclick="select()">Tab</a>',
  ])
    assert.deepEqual(htmlFindings(source, placeholderLink), [], source);
});

test('Angular and Svelte idioms that supply names, states or destinations keep the new rules quiet', () => {
  const svgName = 'a11y-svg-image-missing-name';
  const buttonName = 'a11y-button-missing-name';
  const angularQuiet: [string, string][] = [
    [buttonName, '<button mat-icon-button [attr.aria-label]="closeLabel"><mat-icon>close</mat-icon></button>'],
    [buttonName, '<button [ariaLabel]="closeLabel"></button>'],
    [buttonName, '<button [innerHTML]="label"></button>'],
    [placeholderLink, '<a routerLink="/orders" (click)="track()">Orders</a>'],
    [placeholderLink, '<a [href]="url" (click)="track()">Orders</a>'],
    [placeholderLink, '<a (click)="$event.stopPropagation()">Orders</a>'],
    [missingChecked, '<div role="checkbox" [attr.aria-checked]="checked"></div>'],
    [missingChecked, '<div role="switch" [ariaChecked]="on"></div>'],
    [missingChecked, '<div [attr.role]="role"></div>'],
    [svgName, '<svg role="img" [attr.aria-label]="label"></svg>'],
    [svgName, '<svg role="img" aria-hidden="true"></svg>'],
  ];
  for (const [rule, source] of angularQuiet) {
    assert.deepEqual(angularFindings(source, rule), [], source);
    assert.deepEqual(angularExternalFindings(source, rule), [], source);
  }
  for (const [rule, source] of [
    [buttonName, '<button></button>'],
    // A conditional button that renders has no name either.
    [buttonName, '<button *ngIf="show"></button>'],
    [placeholderLink, '<a (click)="open()">Open</a>'],
    [missingChecked, '<div role="checkbox"></div>'],
    [svgName, '<svg role="img"></svg>'],
  ]) {
    assert.equal(angularFindings(source, rule).length, 1, source);
    assert.equal(angularExternalFindings(source, rule).length, 1, source);
  }

  const svelteQuiet: [string, string][] = [
    [buttonName, '<button aria-label={label}></button>'],
    [buttonName, '<button {...$$restProps}></button>'],
    [buttonName, '<button>{label}</button>'],
    [buttonName, '<button use:tooltip></button>'],
    [buttonName, '{#if show}<button>{label}</button>{/if}'],
    [placeholderLink, '<a href={url} on:click={track}>Orders</a>'],
    [placeholderLink, '<a on:click={(event) => event.stopPropagation()}>Orders</a>'],
    [missingChecked, '<div role="switch" aria-checked={on}></div>'],
    [svgName, '<svg role="img" aria-label={label}></svg>'],
  ];
  for (const [rule, source] of svelteQuiet) assert.deepEqual(svelteFindings(source, rule), [], source);
  for (const [rule, source] of [
    [buttonName, '<button></button>'],
    [placeholderLink, '<a on:click={open}>Open</a>'],
    [missingChecked, '<div role="checkbox"></div>'],
    [svgName, '<svg role="img"></svg>'],
  ])
    assert.equal(svelteFindings(source, rule).length, 1, source);
});

test('placeholder links reuse ancestor visibility within one markup scan', () => {
  const linkCount = 24;
  const maxReadsPerScan = 4;
  const links = '<a onclick="show()">Open dialog</a>'.repeat(linkCount);
  const document = templateDocument('page.html', `<main aria-hidden="false">${links}</main>`, 'html');
  const visibility = attributeNamed(document.roots[0], 'aria-hidden')?.value;
  assert.ok(visibility?.kind === 'static');
  let value = ' '.repeat(4096) + 'FALSE';
  let reads = 0;
  Object.defineProperty(visibility, 'text', {
    get() {
      reads++;
      return value;
    },
  });
  const findings = () => checkMarkup(document).filter(({ ruleId }) => ruleId === placeholderLink);

  assert.equal(findings().length, linkCount);
  assert.ok(reads <= maxReadsPerScan, `Read shared aria-hidden value ${reads} times`);
  value = 'TRUE';
  reads = 0;
  assert.deepEqual(findings(), []);
  assert.ok(reads <= maxReadsPerScan, `Read shared aria-hidden value ${reads} times`);
});

test('SVG placeholder links reuse their nearest namespace boundary', (context) => {
  const ancestorName = 'x'.repeat(2048);
  const svgLink = '<a xlink:href="/help" onclick="show()">Open</a>';
  const linkCount = 24;
  const document = templateDocument(
    'page.html',
    `<svg><${ancestorName}>\n${Array.from({ length: linkCount }, () => svgLink).join('\n')}\n</${ancestorName}></svg>`,
    'html',
  );
  const original = String.prototype.toLowerCase;
  let folds = 0;
  context.mock.method(String.prototype, 'toLowerCase', function (this: string) {
    if (this === ancestorName) folds++;
    return original.call(this);
  });

  assert.deepEqual(
    checkMarkup(document).filter(({ ruleId }) => ruleId === placeholderLink),
    [],
  );
  assert.ok(folds <= 1, `Case-folded the same ancestor tag ${folds} times`);
  const mixed = `<svg><foreignObject>
${svgLink}
<svg><g>${svgLink}</g></svg>
${svgLink}
</foreignObject></svg>`;
  assert.deepEqual(
    htmlFindings(mixed, placeholderLink).map(({ ruleId, line, column }) => [ruleId, line, column]),
    [
      [placeholderLink, 2, 1],
      [placeholderLink, 4, 1],
    ],
  );
});

test('a capture-phase click wrapper is contextual, a bubbling one is still reported', () => {
  const clickable = 'a11y-clickable-non-interactive';
  const capture = jsxFindings(
    'export const A = () => <div onClickCapture={() => track()}><a href="/x">x</a></div>;',
    clickable,
  );
  assert.equal(capture.length, 1);
  assert.match(capture[0].contextualReason ?? '', /capture phase/);
  const bubbling = jsxFindings(
    'export const A = () => <div onClick={() => track()}><a href="/x">x</a></div>;',
    clickable,
  );
  assert.equal(bubbling.length, 1);
  assert.equal(bubbling[0].contextualReason, undefined);
});

test('Vue capture-phase click wrappers stay contextual without hiding mixed, bubbling or custom-button findings', () => {
  const clickable = 'a11y-clickable-non-interactive';
  const vueClickable = (markup: string) =>
    checkTemplateFile('Panel.vue', `<template>${markup}</template>`).filter(({ ruleId }) => ruleId === clickable);
  for (const markup of [
    '<div @click.capture="track"><a href="/x">x</a></div>',
    '<div v-on:click.capture="track"><a href="/x">x</a></div>',
  ]) {
    const findings = vueClickable(markup);
    assert.equal(findings.length, 1, markup);
    assert.match(findings[0].contextualReason ?? '', /capture phase/, markup);
  }
  const bubbling = vueClickable('<div @click="track"><a href="/x">x</a></div>');
  assert.equal(bubbling.length, 1);
  assert.equal(bubbling[0].contextualReason, undefined);
  const mixed = vueClickable('<div @click.capture="track" @click="open"><a href="/x">x</a></div>');
  assert.equal(mixed.length, 1);
  assert.equal(mixed[0].contextualReason, undefined);
  const custom = vueClickable('<div role="button" tabindex="0" @click.capture="open">Open</div>');
  assert.equal(custom.length, 1);
  assert.equal(custom[0].contextualReason, undefined);
  assert.match(custom[0].message, /custom button/);
  const guardedPrevent = checkTemplateFile(
    'Rows.vue',
    '<template><form><button @click.ctrl.capture.prevent="addRow">Add</button></form></template>',
  ).filter(({ ruleId }) => ruleId === 'a11y-button-missing-type');
  assert.equal(guardedPrevent.length, 1);
  assert.deepEqual(
    checkTemplateFile(
      'Rows.vue',
      '<template><form><button @click.capture.prevent="addRow">Add</button></form></template>',
    ).filter(({ ruleId }) => ruleId === 'a11y-button-missing-type'),
    [],
  );
});

test('a lint directive for the click-without-key rule makes the finding contextual only for the next element', () => {
  const clickable = 'a11y-clickable-non-interactive';
  const reasons = (source: string) => jsxFindings(source, clickable).map(({ contextualReason }) => contextualReason);
  const next = [
    'export const A = () => (',
    '  // biome-ignore lint/a11y/useKeyWithClickEvents: forwards focus',
    '  <div onClick={() => open()}>x</div>',
    ');',
  ].join('\n');
  assert.match(reasons(next)[0] ?? '', /lint directive/);
  const stale = [
    '// biome-ignore lint/a11y/useKeyWithClickEvents: forwards focus',
    'const gap = 1;',
    'export const A = () => <div onClick={() => open()}>x</div>;',
  ].join('\n');
  assert.deepEqual(reasons(stale), [undefined]);
  const unrelated = next.replace('lint/a11y/useKeyWithClickEvents', 'lint/style/noNonNullAssertion');
  assert.deepEqual(reasons(unrelated), [undefined]);
  const range = [
    '/* oxlint-disable jsx-a11y/click-events-have-key-events -- reviewed */',
    'export const A = () => <div onClick={() => open()}>x</div>;',
  ].join('\n');
  assert.match(reasons(range)[0] ?? '', /lint directive/);
  const closed = range.replace('export', '/* oxlint-enable */\nexport');
  assert.deepEqual(reasons(closed), [undefined]);
  const html =
    '<!-- eslint-disable-next-line @angular-eslint/template/click-events-have-key-events -->\n<div (click)="open()"></div>';
  const [angular] = angularExternalFindings(html, clickable);
  assert.match(angular.contextualReason ?? '', /lint directive/);
});
