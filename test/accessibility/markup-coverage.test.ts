// What an accessibility scan reads, skips and edits in markup and template files.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import type { Finding, SkippedFile } from '../../lib/shared/types.js';

const cli = path.join(import.meta.dirname, '../../bin/loadwise.js');
const image = '<img src="a.png">';
const overOneMebibyte = (1 << 20) + 1;
// Loadwise reads at most this many sibling scripts to find the component that owns a template.
const siblingScriptLimit = 50;

interface A11yReport {
  scannedFiles: number;
  findings: Finding[];
  skippedFiles?: SkippedFile[];
}

function a11y(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [cli, 'a11y', ...args], { cwd: root, encoding: 'utf8', windowsHide: true });
}

function location({ file, ruleId, line }: Finding) {
  return `${file}:${line} ${ruleId}`;
}

test('a scan reads source folders and templates, and lists the files it cannot read', (context) => {
  const hidden = '<img style="display:none" src="a.png">';
  const root = tempProject(context, {
    'src/page.html': image,
    'src/out/page.html': image,
    'apps/site/page.html': image,
    'packages/web/coverage/page.html': image,
    'docs/_build/page.html': image,
    'site/page.html': image,
    'views/page.html.jinja': image,
    'views/query.sql.jinja': image,
    'views/broken.html.jinja': '{% if show %}<img>',
    'views/oversized.html.jinja': ' '.repeat(overOneMebibyte),
    'views/Oversized.ASTRO': ' '.repeat(overOneMebibyte),
    'views/Large.html': ' '.repeat(overOneMebibyte),
    'views/Pug.vue': `<template lang="pug">\n${'p '.repeat(3000)}\n</template>\n`,
    'views/ScriptOnly.vue': '<script setup lang="ts">\nexport const x = 1;\n</script>\n',
    'app/card.component.html': hidden,
    'app/page.html': hidden,
    'app/inline.ts':
      'import { Component } from \'@angular/core\';\n@Component({\n  template: `\n    <img src="a.png">\n  `,\n})\nexport class Inline {}\n',
    ...Object.fromEntries(
      Array.from({ length: siblingScriptLimit }, (_, index) => [`app/helper${index}.ts`, 'export {};\n']),
    ),
  });
  const result = a11y(root, '--json');
  const report: A11yReport = JSON.parse(result.stdout);
  assert.deepEqual(report.findings.map(location).sort(), [
    'app/card.component.html:1 a11y-img-missing-alt',
    'app/inline.ts:4 a11y-img-missing-alt',
    'apps/site/page.html:1 a11y-img-missing-alt',
    'src/out/page.html:1 a11y-img-missing-alt',
    'src/page.html:1 a11y-img-missing-alt',
    'views/page.html.jinja:1 a11y-img-missing-alt',
  ]);
  const skipped = Object.fromEntries((report.skippedFiles ?? []).map(({ file, reason }) => [file, reason]));
  assert.match(skipped['views/broken.html.jinja'] ?? '', /unsupported or unclosed Jinja/);
  assert.match(skipped['views/oversized.html.jinja'] ?? '', /Jinja source exceeds the 1 MiB size limit/);
  assert.match(skipped['views/Oversized.ASTRO'] ?? '', /Astro source exceeds the 1 MiB size limit/);
  assert.match(skipped['views/Large.html'] ?? '', /HTML source exceeds the 1 MiB size limit/);
  assert.match(skipped['views/Pug.vue'] ?? '', /lang="pug"/);
  assert.equal(Object.keys(skipped).length, 5);
});

test('reviewed accessibility fixes wait for --only, then apply exactly the chosen edit', (context) => {
  const files = {
    'tab.html': '<button type="button" tabindex="3">Menu</button>',
    'zoom.html': '<meta name="viewport" content="width=device-width, user-scalable=no">',
    'card.ts': `import { Component } from '@angular/core';\n@Component({ template: "<form><button (click)='cancel()'>Cancel</button></form>" })\nexport class Card {}\n`,
  };
  const root = tempProject(context, files);
  const read = (file: string) => fs.readFileSync(path.join(root, file), 'utf8');
  const report: A11yReport = JSON.parse(a11y(root, '--json').stdout);
  a11y(root, '--fix', '--yes');
  for (const [file, source] of Object.entries(files)) assert.equal(read(file), source);
  const ids = report.findings.map(({ id }) => id).join(',');
  const applied = a11y(root, '--fix', '--only', ids, '--no-format', '--no-comments');
  assert.equal(applied.status, 0, applied.stderr);
  assert.equal(read('tab.html'), '<button type="button" tabindex="0">Menu</button>');
  assert.equal(read('zoom.html'), '<meta name="viewport" content="width=device-width">');
  assert.equal(read('card.ts'), files['card.ts'].replace('<button', "<button type='button'"));
});
