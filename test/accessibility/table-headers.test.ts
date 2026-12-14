import assert from 'node:assert/strict';
import test from 'node:test';
import { checkTemplateFile } from './check-template-file.js';

const missingHeaders = 'a11y-data-table-missing-headers';
const rows = '<tr><td>Apples</td><td>18</td></tr><tr><td>Pears</td><td>8</td></tr>';

function findings(source: string, file = 'page.html') {
  return checkTemplateFile(file, source).filter(({ ruleId }) => ruleId === missingHeaders);
}

test('named rectangular tables using only data cells need header associations', () => {
  const captioned = `<main>\n  <table><caption>Sales</caption>${rows}</table>\n</main>`;
  assert.deepEqual(
    findings(captioned).map(({ line, column }) => [line, column]),
    [[2, 3]],
  );
  assert.equal(findings(`<table aria-label="Sales"><tbody>${rows}</tbody></table>`, 'page.htm').length, 1);
  assert.equal(findings(`<table><caption>Sales</caption><colgroup><col><col></colgroup>${rows}</table>`).length, 1);
});

test('only complete relationships in static tables support a header review', () => {
  for (const source of [
    `<table>${rows}</table>`,
    `<table aria-label="Layout" role="presentation">${rows}</table>`,
    `<table aria-labelledby="outside">${rows}</table>`,
    `<table aria-label="Sales" aria-describedby="detail">${rows}</table>`,
    `<table><caption>Sales</caption><tr><th scope="col">Fruit</th><th scope="col">Count</th></tr>${rows}</table>`,
    `<table><caption>Sales</caption><tr><td role="columnheader">Fruit</td><td>Count</td></tr>${rows}</table>`,
    `<table><caption>Sales</caption><tr><td colspan="2">Total</td></tr>${rows}</table>`,
    `<table><caption>Sales</caption>${rows}<tr><td>Totals</td></tr></table>`,
    `<table><caption>Sales</caption>${rows}</table><script src="responsive.js"></script>`,
    `<table><caption>{{ tableName }}</caption>${rows}</table>`,
    `<table><caption hidden>Sales</caption>${rows}</table>`,
    `<iframe><table><caption>Sales</caption>${rows}</table></iframe>`,
    `<table><caption>Sales</caption>${rows.replace('Pears', '<x-product></x-product>')}</table>`,
    '<table aria-label="Sales"><tr><td>Apples</td><td>18</td></tr></table>',
  ])
    assert.deepEqual(findings(source), [], source);
  assert.deepEqual(findings(`<template><table><caption>Sales</caption>${rows}</table></template>`, 'Table.vue'), []);
});

test('defers tables with inline styles on the table or an ancestor', () => {
  const table = `<table><caption>Sales</caption>${rows}</table>`;
  for (const source of [
    table.replace('<table>', '<table style="display:none">'),
    `<div style="visibility:hidden">${table}</div>`,
  ])
    assert.deepEqual(findings(source), [], source);
  assert.deepEqual(
    findings(table).map(({ line, column }) => [line, column]),
    [[1, 1]],
  );
});

test('character references that render only whitespace do not provide a table name', () => {
  for (const caption of ['&#32;', '&#X0020', '&nbsp;&Tab;&#10;', '&ThickSpace;']) {
    const table = `<table><caption>${caption}</caption>${rows}</table>`;
    assert.deepEqual(findings(table), [], table);
  }
  assert.deepEqual(findings(`<table aria-label="&#32;">${rows}</table>`), []);
  for (const caption of ['&#83;ales', 'Sales &amp; costs']) {
    const table = `<table><caption>${caption}</caption>${rows}</table>`;
    assert.deepEqual(
      findings(table).map(({ line, column }) => [line, column]),
      [[1, 1]],
    );
  }
});

test('a named keypad layout is quiet while data tables may contain an action cell', () => {
  const controls =
    '<tr><td><button>1</button></td><td><button>2</button></td></tr>' +
    '<tr><td><button>3</button></td><td><span><button>4</button></span></td></tr>';
  assert.deepEqual(findings(`<table aria-label="Calculator keypad">${controls}</table>`), []);
  const sales = `<table><caption>Sales</caption>${rows.replace('18', '<button>Details</button>')}</table>`;
  assert.deepEqual(
    findings(sales).map(({ line, column }) => [line, column]),
    [[1, 1]],
  );
});
