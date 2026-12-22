// The HTML reader drops data islands from a file over the 1 MiB limit without moving any markup. The cases mirror
// engine/internal/shared/system/html_source_test.go.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { scanMarkupFiles } from '../../lib/accessibility/markup-files.js';
import { compactHtmlDataBlocks } from '../../lib/shared/system/html-source.js';
import { tempDirectory } from '../shared/temp-project.js';

const image = 'A'.repeat(1100);
const cases: { name: string; input: string; want: string | undefined }[] = [
  {
    name: 'a JSON block ending its line',
    input: '<p>a</p>\n<script type="application/json" id="d">{"k":"v"}</script>\n<img src="x.png">\n',
    want: '<p>a</p>\n<script type="application/json" id="d"></script>\n<img src="x.png">\n',
  },
  {
    name: 'a JSON-LD block with markup after it keeps its last line',
    input: `<script type='application/ld+json'>\n{"a":1,\n"b":2}</script><img src="y.png">\n`,
    want: `<script type='application/ld+json'>\n\n"b":2}</script><img src="y.png">\n`,
  },
  {
    name: 'a type with parameters and any case',
    input: '<SCRIPT TYPE=" Application/JSON; charset=utf-8">[1]</SCRIPT >\n',
    want: '<SCRIPT TYPE=" Application/JSON; charset=utf-8"></SCRIPT >\n',
  },
  {
    name: 'a type padded with every HTML space',
    input: '<script type="\t\n\f\r application/ld+json \r\f\n\t">[1]</script>\n',
    want: '<script type="\t\n\f\r application/ld+json \r\f\n\t"></script>\n',
  },
  {
    name: 'a type padded with a space HTML does not trim',
    input: '<script type="application/json\u000b">[1]</script>\n',
    want: undefined,
  },
  {
    name: 'an executable script, even one holding a data block in a string',
    input: '<script>let a = "<script type=application/json>x</script>";</script>\n',
    want: undefined,
  },
  {
    name: 'a commented-out block',
    input: '<!-- <script type="application/json">x</script> -->\n',
    want: undefined,
  },
  {
    name: 'a long data URI ending its line',
    input: `<img alt=""\n  src="data:image/png;base64,${image}" >\n`,
    want: '<img alt=""\n  src="data:image/png;base64," >\n',
  },
  {
    name: 'a long data URI followed by another attribute',
    input: `<img src="data:image/png;base64,${image}" alt="">\n`,
    want: undefined,
  },
  {
    name: 'a short data URI',
    input: `<img alt=""\n  src="data:image/png;base64,${'A'.repeat(100)}">\n`,
    want: undefined,
  },
  {
    name: 'an unterminated attribute',
    input: '<script type="application/json>{}</script>\n',
    want: undefined,
  },
];

for (const { name, input, want } of cases) {
  test(`compactHtmlDataBlocks: ${name}`, () => {
    assert.equal(compactHtmlDataBlocks(Buffer.from(input), 1 << 20)?.toString('utf8'), want);
  });
}

test('compactHtmlDataBlocks refuses a result over the limit', () => {
  const input = Buffer.from(`<script type="application/json">{}</script>\n${'<p>x</p>'.repeat(10)}`);
  assert.equal(compactHtmlDataBlocks(input, 40), undefined);
});

function position(text: string, needle: string): { line: number; column: number } {
  const offset = text.indexOf(needle);
  const before = text.slice(0, offset);
  return { line: before.split('\n').length, column: offset - before.lastIndexOf('\n') };
}

test('an HTML file over 1 MiB is scanned without its data islands at the original lines and columns', (context) => {
  const directory = tempDirectory(context, 'loadwise-html-data-');
  const file = path.join(directory, 'onboarding.html');
  const html = [
    '<!doctype html>',
    '<html lang="en"><head><title>Onboarding</title></head><body>',
    '<img src="before.png">',
    `<script type="application/json" id="data">{"pages":"${'a'.repeat(1 << 20)}"}</script>`,
    '<script>const data = JSON.parse(document.getElementById("data").textContent);</script>',
    '  <img src="after.png">',
    '<script type="application/ld+json">',
    `{"name":"${'b'.repeat(4096)}",`,
    '"x":1}</script><img src="same-line.png">',
    '</body></html>',
    '',
  ].join('\n');
  fs.writeFileSync(file, html);
  assert.ok(fs.statSync(file).size > 1 << 20);

  const result = scanMarkupFiles({ roots: [], explicitFiles: [file] });
  assert.equal(result.skippedFiles, undefined);
  assert.equal(result.scannedFiles, 1);
  assert.deepEqual(
    result.findings.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    ['<img src="before.png"', '<img src="after.png"', '<img src="same-line.png"'].map((needle) => ({
      ruleId: 'a11y-img-missing-alt',
      ...position(html, needle),
    })),
  );
});

test('an HTML file over 1 MiB without data islands stays skipped', (context) => {
  const directory = tempDirectory(context, 'loadwise-html-code-');
  const file = path.join(directory, 'bundle.html');
  fs.writeFileSync(file, `<img src="x.png">\n<script>var x = "${'c'.repeat(1 << 20)}";</script>\n`);
  const result = scanMarkupFiles({ roots: [], explicitFiles: [file] });
  assert.equal(result.scannedFiles, 0);
  assert.match(result.skippedFiles?.[0]?.reason ?? '', /exceeds the 1 MiB size limit/);
});
