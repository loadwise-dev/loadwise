import assert from 'node:assert/strict';
import test from 'node:test';
import { checkTemplateFile } from './check-template-file.js';

const ruleId = 'a11y-competing-autofocus';
const search = '<input autofocus aria-label="Search">';
const launch = '<button autofocus="false">Open</button>';

function page(body: string, head = ''): string {
  return `<!doctype html>\n<html lang="en"><head>${head}</head>\n<body>\n${body}\n</body></html>`;
}

function autofocusFindings(source: string, file = 'page.html') {
  return checkTemplateFile(file, source).filter((finding) => finding.ruleId === ruleId);
}

test('competing static autofocus targets identify one pair per scope for review', () => {
  const source = page(
    [
      search,
      launch,
      '<select autofocus aria-label="Category"></select>',
      '<dialog open>',
      search,
      launch,
      '</dialog>',
    ].join('\n'),
  );
  const findings = autofocusFindings(source);
  assert.deepEqual(
    findings.map(({ ruleId, line, column, related }) => [ruleId, line, column, related]),
    [
      [ruleId, 5, 1, [{ file: 'page.html', line: 4, column: 1 }]],
      [ruleId, 9, 1, [{ file: 'page.html', line: 8, column: 1 }]],
    ],
  );
  assert.ok(findings.every(({ contextualReason, fix }) => contextualReason?.includes('initial focus') && !fix));
});

test('autofocus review defers fragments, managed focus, separate scopes and uncertain visibility', () => {
  const controls = search + launch;
  for (const source of [
    controls,
    page(search),
    page(search + '<dialog open>' + launch + '</dialog>'),
    page(search + '<dialog>' + controls + '</dialog>'),
    page(search + '<div popover>' + controls + '</div>'),
    page(search + '<div inert>' + launch + '</div>'),
    page(search + '<div style="visibility:hidden">' + launch + '</div>'),
    page(search + '<fieldset disabled>' + launch + '</fieldset>'),
    page(search + '<input autofocus type="hidden">'),
    page(search + '<noscript>' + launch + '</noscript>'),
    page(search + '<input autofocus disabled aria-label="Blocked">'),
    page(search + '<custom-wrapper>' + launch + '</custom-wrapper>'),
    page(controls, '<script src="focus.js"></script>'),
    page(controls + '<div onload="manageFocus()"></div>'),
    page(controls, '<style>button{visibility:hidden}</style>'),
    page(controls, '<link rel="STYLESHEET" href="focus.css">'),
    page(controls + '{% include "layout.html" %}'),
  ])
    assert.deepEqual(autofocusFindings(source), [], source);
  assert.deepEqual(autofocusFindings(page(controls), 'view.component.html'), []);
  assert.deepEqual(autofocusFindings(`<template>${controls}</template>`, 'Page.vue'), []);
});

test('only the first summary or legend branch keeps its autofocus controls available', () => {
  for (const [parent, branch] of [
    ['details', 'summary'],
    ['fieldset disabled', 'legend'],
  ]) {
    const wrapper = (content: string) => page(search + `<${parent}>${content}</${parent.split(' ')[0]}>`);
    const target = `<${branch}>${launch}</${branch}>`;
    assert.equal(autofocusFindings(wrapper(target)).length, 1);
    assert.equal(autofocusFindings(wrapper(`<${branch}>First</${branch}>` + target)).length, 0);
    assert.equal(autofocusFindings(wrapper(launch)).length, 0);
  }
});

test('fallback buttons do not compete with a visible autofocus control', () => {
  for (const container of ['audio', 'video', 'object']) {
    const fallback = `<${container}>${launch}</${container}>`;
    assert.deepEqual(autofocusFindings(page([search, fallback].join('\n'))), [], container);
  }
  assert.deepEqual(
    autofocusFindings(page([search, launch].join('\n'))).map(({ ruleId, line, column }) => [ruleId, line, column]),
    [[ruleId, 5, 1]],
  );
});

test('encoded input types defer autofocus while a literal text input still counts', () => {
  for (const inputType of ['h&#105;dden', 'h&#x69;dden']) {
    const input = `<input autofocus type="${inputType}" aria-label="Search">`;
    assert.deepEqual(autofocusFindings(page([input, launch].join('\n'))), [], inputType);
  }
  const text = '<input autofocus type="text" aria-label="Search">';
  assert.deepEqual(
    autofocusFindings(page([text, launch].join('\n'))).map(({ ruleId, line, column }) => [ruleId, line, column]),
    [[ruleId, 5, 1]],
  );
});

test('a self-closing slash on a hidden non-void HTML tag keeps its controls hidden', () => {
  assert.deepEqual(autofocusFindings(page(['<div hidden/>', search, launch].join('\n'))), []);
  const source = page(['<div hidden/>', search, '</div>', search, launch].join('\n'));
  assert.deepEqual(
    autofocusFindings(source).map(({ ruleId, line, column, related }) => [ruleId, line, column, related]),
    [[ruleId, 8, 1, [{ file: 'page.html', line: 7, column: 1 }]]],
  );
});

test('self-closing SVG and MathML elements leave subsequent HTML controls visible', () => {
  const source = page(['<svg/>', '<math/>', search, launch].join('\n'));
  assert.deepEqual(
    autofocusFindings(source).map(({ ruleId, line, column }) => [ruleId, line, column]),
    [[ruleId, 7, 1]],
  );
});
