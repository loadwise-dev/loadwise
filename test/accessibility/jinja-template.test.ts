import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { hasFrontendSources } from '../../lib/shared/frontend-detect.js';
import { isMarkupFile, scanMarkupFiles } from '../../lib/accessibility/markup-files.js';
import { analyzeTemplateFile } from '../../lib/accessibility/template-file.js';
import { classifyChange, watchedGlobs } from '../../lib/editor/workspace-files.js';
import { buildFix, createFileCache, loadBuilders } from '../../lib/performance/site-fix.js';
import { tempDirectory } from '../shared/temp-project.js';

function sites(file: string, text: string) {
  return analyzeTemplateFile(file, text).findings.map(({ ruleId, line, column }) => [ruleId, line, column]);
}

test('Jinja-only folders and named HTML templates are recognized as accessibility inputs', (context) => {
  const directory = tempDirectory(context, 'loadwise-jinja-');
  const views = path.join(directory, 'views');
  fs.mkdirSync(views);
  const file = path.join(views, 'page.html.jinja');
  fs.writeFileSync(file, '<img src="/hero.png">');
  fs.writeFileSync(path.join(views, 'plain-text.jinja'), '<img src="/not-html.png">');

  assert.ok(hasFrontendSources(directory));
  assert.ok(isMarkupFile(file));
  assert.ok(isMarkupFile('component.htm.j2'));
  assert.equal(isMarkupFile('template.sql.jinja'), false);
  assert.equal(classifyChange(directory, file), 'source');
  assert.equal(classifyChange(directory, path.join(views, 'plain-text.jinja')), 'ignored');
  assert.ok(watchedGlobs.includes('**/*.{html,htm}.{jinja,jinja2,j2}'));
  for (const input of [
    { roots: [directory], explicitFiles: [] },
    { roots: [], explicitFiles: [file] },
  ]) {
    const result = scanMarkupFiles(input);
    assert.equal(result.scannedFiles, 1);
    assert.deepEqual(
      result.findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
      [['a11y-img-missing-alt', 1, 1]],
    );
  }
});

test('Jinja keeps literal HTML locations and skips template-only and dynamically supplied markup', () => {
  const file = 'page.html.jinja2';
  const text = [
    '{# <img src="comment.png"> #}',
    '{%- raw -%}<img src="raw.png">{%- endraw -%}',
    '{% if show %}<img src="then.png">{% else %}<img src="otherwise.png">{% endif %}',
    '{% for item in items %}{% if item.show %}<img src="nested.png">{% endif %}{% endfor %}',
    `{{ {'message': "<img src='expression.png'> }} 🐈"} }}`,
    '<{{ tag }} src="dynamic.png">',
    '<img {% if show %}alt="maybe"{% endif %} src="optional.png">',
    '<img src="computed.png" alt="{{ label }}">',
    '<img a{{ suffix }}="computed attribute name">',
    '<img {{ extra_attributes }} src="computed.png">',
    '<img src="{{ source }}">',
    '🐈 <img src="/hero.png">',
    '<input><h1>Start</h1><h3>Maybe preceded by an included heading</h3>',
  ].join('\r\n');
  assert.deepEqual(sites(file, text), [
    ['a11y-img-missing-alt', 11, 1],
    ['a11y-img-missing-alt', 12, 4],
  ]);

  // Dynamic tag wrapping raw-like content must not expose its body as literal markup.
  const dynamicWrapped = `<{{ tag_name }}>const sample = '<img src="photo.png">';</{{ tag_name }}>\n<img src="literal.png">`;
  assert.deepEqual(sites(file, dynamicWrapped), [['a11y-img-missing-alt', 2, 1]]);

  // A dynamic name may be a raw-text element, so a slash, an inner closer or a literal closer must not expose its body.
  for (const quietTemplate of [
    `<{{ tag }}/>\nconst example = "<img src='example.png'>";\n</{{ tag }}>`,
    `<{{ outer }}>\n// <{{ inner }}></{{ inner }}>\nconst example = "<img src='example.png'>";\n</{{ outer }}>`,
    `<{{ tag }}>\nconst example = "<img src='example.png'>";\n</script>`,
  ]) {
    assert.deepEqual(sites(file, quietTemplate), []);
  }
  assert.deepEqual(sites(file, `<{{ tag }}>\n</script>\n<img src="literal.png">`), [['a11y-img-missing-alt', 3, 1]]);

  // Literal script control has no findings and is not skipped.
  const literalScript = `<script>\nconst example = "<img src='example.png'>";\n</script>`;
  assert.deepEqual(analyzeTemplateFile(file, literalScript).findings, []);
  assert.equal(analyzeTemplateFile(file, literalScript).skipReason, undefined);
});

test('Jinja leaves malformed or unsupported template syntax as incomplete coverage', (context) => {
  const directory = tempDirectory(context, 'loadwise-jinja-unsupported-');
  const cases = [
    '{% if show %}<img>',
    '{% if show %}<img>{% endfor %}',
    '{% raw %}<img>',
    '{% unsupported %}<img>',
    '{% if module %}<script type="module">{% else %}<script>{% endif %}\nconst example = "<img src=\'example.png\'>";\n</script>',
    '<scr{# note #}ipt>\nconst example = "<img src=\'example.png\'>";\n</script>',
    `{{ '<img>' `,
  ];
  for (const text of cases) {
    const result = analyzeTemplateFile('page.html.jinja', text);
    assert.deepEqual(result.findings, []);
    assert.match(result.skipReason ?? '', /unsupported or unclosed Jinja/);
  }
  const file = path.join(directory, 'page.html.jinja');
  fs.writeFileSync(file, cases[0]);
  context.mock.method(process.stderr, 'write', () => true);
  const result = scanMarkupFiles({ roots: [directory], explicitFiles: [] });
  assert.equal(result.scannedFiles, 0);
  assert.equal(result.skippedFiles?.length, 1);
});

test('Jinja child templates and translation blocks are read without skipping the file', (context) => {
  const child = '{% extends "base.html" %}\n<img src="unused.png">\n{% block content %}<img src="a.png">{% endblock %}';
  const before = '<img src="before.png">\n{%- extends layout -%}\n<img src="ignored.png">';
  const translated =
    '{% trans %}<img src="a.png">{% pluralize %}<img src="b.png">{% endtrans %}\n<img src="literal.png">';
  assert.deepEqual(analyzeTemplateFile('page.html.j2', child), { findings: [] });
  assert.deepEqual(sites('page.html.j2', before), [['a11y-img-missing-alt', 1, 1]]);
  assert.deepEqual(sites('page.html.j2', translated), [['a11y-img-missing-alt', 2, 1]]);

  const directory = tempDirectory(context, 'loadwise-jinja-extends-');
  fs.writeFileSync(path.join(directory, 'page.html.j2'), child);
  const result = scanMarkupFiles({ roots: [directory], explicitFiles: [] });
  assert.equal(result.scannedFiles, 1);
  assert.deepEqual(result.skippedFiles ?? [], []);
});

test('oversized Jinja templates do not stop scans of other inputs', (context) => {
  const directory = tempDirectory(context, 'loadwise-jinja-size-');
  const oversized = path.join(directory, 'oversized.html.jinja');
  const literal = path.join(directory, 'small.html.jinja');
  fs.writeFileSync(oversized, ' '.repeat((1 << 20) + 1));
  fs.writeFileSync(literal, '<img src="hero.png">');
  context.mock.method(process.stderr, 'write', () => true);
  const result = scanMarkupFiles({ roots: [directory], explicitFiles: [] });
  assert.equal(result.scannedFiles, 1);
  assert.equal(result.findings.length, 1);
  assert.match(result.skippedFiles?.[0].reason ?? '', /Jinja source exceeds the 1 MiB size limit/);
});

test('literal Jinja diagnostics do not offer native HTML rewrites', async (context) => {
  const directory = tempDirectory(context, 'loadwise-jinja-review-');
  const file = path.join(directory, 'page.htm.j2');
  const text = '<form><button onclick="validate()">Continue</button></form>';
  fs.writeFileSync(file, text);
  const finding = analyzeTemplateFile(file, text).findings.find(({ ruleId }) => ruleId === 'a11y-button-missing-type');
  assert.ok(finding);
  assert.ok(await loadBuilders());
  assert.equal(buildFix(finding, createFileCache()), undefined);
});
