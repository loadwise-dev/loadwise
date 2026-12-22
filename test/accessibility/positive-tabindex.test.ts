import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { applyChosenFixes, applyFixes } from '../../lib/performance/cli/fix-cli.js';
import { assignFindingIds } from '../../lib/shared/reporting/declared-finding-ids.js';
import { buildFix, createFileCache, loadBuilders } from '../../lib/performance/site-fix.js';
import { tempDirectory } from '../shared/temp-project.js';
import { checkTemplateFile } from './check-template-file.js';

const ruleId = 'a11y-positive-tabindex';

function tabFindings(file: string, source: string) {
  return checkTemplateFile(file, source).filter((finding) => finding.ruleId === ruleId);
}

test('positive tabindex previews a value-only reviewed edit and applies exactly the chosen id', async (context) => {
  const directory = tempDirectory(context, 'loadwise-tabindex-');
  const file = path.join(directory, 'page.html');
  const source = '<input TABINDEX = " +4 " aria-label="Search" />\n<button tabindex=5>Continue</button>\n';
  const updated = source.replace('+4', '0');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  fs.writeFileSync(file, source);
  assert.ok(await loadBuilders());
  const findings = assignFindingIds(tabFindings(file, source), directory);
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
    [
      [ruleId, 1, 8],
      [ruleId, 2, 9],
    ],
  );
  const preview = buildFix(findings[0], createFileCache());
  assert.equal(preview?.requiresReview, true);
  assert.equal(preview?.changes[0].after, updated.split('\n')[0]);
  assert.equal(buildFix(findings[1], createFileCache())?.changes[0].after, '<button tabindex=0>Continue</button>');
  assert.equal(fs.readFileSync(file, 'utf8'), source);

  context.mock.method(console, 'log', () => {});
  const options = { checker: 'a11y', project: null, roots: [directory], format: false };
  assert.equal(await applyFixes(findings, { ...options, all: true }), 0);
  assert.equal(fs.readFileSync(file, 'utf8'), source);
  const id = findings[0].id;
  assert.ok(id);
  assert.equal(await applyChosenFixes(findings, [id], options), 0);
  assert.equal(fs.readFileSync(file, 'utf8'), updated);
  assert.deepEqual(
    tabFindings(file, updated).map(({ line }) => line),
    [2],
  );
  assert.equal(buildFix(findings[0], createFileCache()), undefined);
});

test('positive tabindex findings in uncertain or managed contexts receive no edit', async (context) => {
  const directory = tempDirectory(context, 'loadwise-tabindex-quiet-');
  const file = path.join(directory, 'page.html');
  const input = '<input tabindex="4" aria-label="Search">';
  const cases = [
    '<input tabindex="0">',
    '<input tabindex="-1">',
    '<input tabindex="{{ order }}">',
    '<input tabindex="4" tabindex="5">',
    '<input type="h&#105;dden" tabindex="4">',
    '<input disabled tabindex="4">',
    '<input type="radio" tabindex="4">',
    '<input tabindex=4/>',
    '<div tabindex="4"></div>',
    `<div inert>${input}</div>`,
    `<div hidden/>${input}`,
    `<fieldset disabled>${input}</fieldset>`,
    `<div role="listbox">${input}</div>`,
    `<custom-widget>${input}</custom-widget>`,
    `<template>${input}</template>`,
    `<input tabindex="4" onkeydown="move()">`,
    `${input}<script src="focus.js"></script>`,
    `<link rel="stylesheet" href="focus.css">${input}`,
  ];
  assert.ok(await loadBuilders());
  for (const source of cases) {
    fs.writeFileSync(file, source);
    for (const finding of tabFindings(file, source)) {
      assert.equal(buildFix(finding, createFileCache()), undefined, source);
    }
  }
});
