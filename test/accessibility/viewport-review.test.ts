import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { assignFindingIds } from '../../lib/shared/reporting/declared-finding-ids.js';
import { applyChosenFixes, applyFixes } from '../../lib/performance/cli/fix-cli.js';
import { buildFix, createFileCache, loadBuilders } from '../../lib/performance/site-fix.js';
import { tempDirectory } from '../shared/temp-project.js';
import { checkTemplateFile } from './check-template-file.js';

const ruleId = 'a11y-viewport-zoom-disabled';

function viewportFindings(file: string, source: string) {
  return checkTemplateFile(file, source).filter((finding) => finding.ruleId === ruleId);
}

test('viewport review removes only one blocking directive and its separator', async (context) => {
  const directory = tempDirectory(context, 'loadwise-viewport-');
  const file = path.join(directory, 'index.html');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  assert.ok(await loadBuilders());
  context.mock.method(console, 'log', () => {});
  const options = { checker: 'a11y', project: null, roots: [directory], format: false };
  const pairs = [
    ['  USER-SCALABLE = NO, width=device-width', '  width=device-width'],
    ['width=device-width, user-scalable=0,  viewport-fit=cover', 'width=device-width,  viewport-fit=cover'],
    ['WIDTH=device-width, initial-scale=1, user-scalable=no  ', 'WIDTH=device-width, initial-scale=1  '],
  ];
  for (const [before, after] of pairs) {
    const source = `<head><meta data-copy="content='other'" NAME=viewport CONTENT = '${before}'></head>\n`;
    const updated = source.replace(before, after);
    fs.writeFileSync(file, source);
    const findings = assignFindingIds(viewportFindings(file, source), directory);
    assert.equal(findings.length, 1, source);
    const [finding] = findings;
    const preview = buildFix(finding, createFileCache());
    assert.equal(preview?.requiresReview, true, source);
    assert.equal(preview?.changes[0].after, updated.trimEnd());
    assert.equal(await applyFixes(findings, { ...options, all: true }), 0);
    assert.equal(fs.readFileSync(file, 'utf8'), source);
    assert.ok(finding.id);
    assert.equal(await applyChosenFixes(findings, [finding.id], options), 0);
    assert.equal(fs.readFileSync(file, 'utf8'), updated);
    assert.deepEqual(viewportFindings(file, updated), []);
    assert.equal(buildFix(finding, createFileCache()), undefined);
  }
});

test('ambiguous viewport restrictions stay manual', async (context) => {
  const directory = tempDirectory(context, 'loadwise-viewport-manual-');
  const file = path.join(directory, 'index.html');
  const viewport = '<meta name="viewport" content="width=device-width, user-scalable=no">';
  const unquoted = '<meta name=viewport content=width=device-width,user-scalable=no>';
  const cases = [
    viewport.replace('user-scalable=no', 'user-scalable=no, maximum-scale=5'),
    viewport.replace('user-scalable=no', 'user-scalable=no, width=320'),
    viewport.replace('user-scalable=no', 'user-scalable=no, user-scalable=no'),
    viewport.replace('user-scalable=no', 'user-scalable=no,'),
    viewport.replace('user-scalable=no', 'user-scalable=false'),
    viewport.replace('width=device-width, ', ''),
    viewport.replace('width=device-width, ', 'width=device-width; '),
    viewport.replace('width=device-width, ', 'width=device-width, initial-scale, '),
    viewport.replace('width=device-width, ', 'width=device-width, initial-scale={{ scale }}, '),
    viewport.replace('width=device-width, ', 'width=device-width, initial-scale=&#49;, '),
    viewport.replace('name="viewport"', 'name="viewport" name="description"'),
    viewport.replace('content=', 'content="user-scalable=no" content='),
    viewport.slice(0, -1),
    `<template>${viewport}</template>`,
    `${viewport}<meta name="viewport" content="width=device-width">`,
    `${viewport}<meta name="viewp&#111;rt" content="width=device-width">`,
    `${viewport}<meta name="{{ metaName }}" content="width=device-width">`,
    unquoted,
  ];
  assert.ok(await loadBuilders());
  for (const source of cases) {
    fs.writeFileSync(file, source);
    for (const finding of viewportFindings(file, source)) {
      assert.equal(buildFix(finding, createFileCache()), undefined, source);
    }
  }
  const angular = path.join(directory, 'page.component.html');
  fs.writeFileSync(angular, viewport);
  const [angularFinding] = viewportFindings(angular, viewport);
  assert.ok(angularFinding);
  assert.equal(buildFix(angularFinding, createFileCache()), undefined);
  assert.deepEqual(viewportFindings(file, viewport.replace('user-scalable=no', 'user-scalable=yes')), []);
});
