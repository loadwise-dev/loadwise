import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { disableZedAutoUpdate } from '../../lib/editor/zed-settings.js';
import { maskJsonComments } from '../../lib/shared/system/jsonc-config.js';
import { tempDirectory } from '../shared/temp-project.js';

function settingsFile(context: { after(cleanup: () => void): void }, content?: string): string {
  const file = path.join(tempDirectory(context, 'loadwise-zed-settings-'), 'Zed config', 'settings.json');
  if (content !== undefined) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, content);
  }
  return file;
}

function parseJsonc(file: string): unknown {
  const masked = maskJsonComments(file, fs.readFileSync(file, 'utf8'));
  return JSON.parse(masked.replaceAll(/,(\s*[}\]])/g, '$1'));
}

test('Zed auto-update opt-out creates a missing settings file', (context) => {
  const file = settingsFile(context);
  assert.deepEqual(disableZedAutoUpdate(file, 'loadwise'), { status: 'written' });
  assert.deepEqual(JSON.parse(fs.readFileSync(file, 'utf8')), { auto_update_extensions: { loadwise: false } });
});

test('Zed keeps the byte order mark and comment offsets when inserting the opt-out', (context) => {
  const file = settingsFile(context, '\uFEFF// settings\n{"auto_update_extensions": {}}');
  assert.equal(disableZedAutoUpdate(file, 'loadwise').status, 'written');
  assert.equal(fs.readFileSync(file, 'utf8'), '\uFEFF// settings\n{"auto_update_extensions": { "loadwise": false }}');
  assert.equal(disableZedAutoUpdate(file, 'loadwise').status, 'unchanged');
});

test('Zed auto-update opt-out keeps comments, trailing commas and other settings, and is idempotent', (context) => {
  const original = [
    '// Zed settings',
    '{',
    '  /* theme: "One Dark" } */',
    '  "theme": "One Light", // keep',
    '  "url": "http://example.test/{not-an-object}",',
    '  "lsp": { "loadwise": { "binary": { "path": "C:\\\\tools\\\\node.exe" } } },',
    '}',
    '',
  ].join('\n');
  const file = settingsFile(context, original);
  assert.deepEqual(disableZedAutoUpdate(file, 'loadwise'), { status: 'written' });
  const written = fs.readFileSync(file, 'utf8');
  for (const line of original.split('\n')) assert.ok(written.includes(line), line);
  assert.deepEqual(parseJsonc(file), {
    auto_update_extensions: { loadwise: false },
    theme: 'One Light',
    url: 'http://example.test/{not-an-object}',
    lsp: { loadwise: { binary: { path: 'C:\\tools\\node.exe' } } },
  });
  assert.deepEqual(disableZedAutoUpdate(file, 'loadwise'), { status: 'unchanged' });
  assert.equal(fs.readFileSync(file, 'utf8'), written);
});

test('Zed auto-update opt-out joins an existing auto_update_extensions object', (context) => {
  const file = settingsFile(
    context,
    '{\n  "vim_mode": true,\n  // pinned\n  "auto_update_extensions": { "html": false, },\n}\n',
  );
  assert.deepEqual(disableZedAutoUpdate(file, 'loadwise'), { status: 'written' });
  assert.ok(
    fs
      .readFileSync(file, 'utf8')
      .includes('// pinned\n  "auto_update_extensions": { "loadwise": false, "html": false, },'),
  );
  assert.deepEqual(parseJsonc(file), { vim_mode: true, auto_update_extensions: { loadwise: false, html: false } });

  const empty = settingsFile(context, '{ "auto_update_extensions": {} }');
  disableZedAutoUpdate(empty, 'loadwise');
  assert.deepEqual(parseJsonc(empty), { auto_update_extensions: { loadwise: false } });

  // Zed reads the last of repeated keys, so the opt-out must land there.
  const repeated = settingsFile(context, '{ "auto_update_extensions": 1, "auto_update_extensions": {} }');
  disableZedAutoUpdate(repeated, 'loadwise');
  assert.deepEqual(parseJsonc(repeated), { auto_update_extensions: { loadwise: false } });
  assert.deepEqual(disableZedAutoUpdate(repeated, 'loadwise'), { status: 'unchanged' });
});

test('Zed auto-update opt-out keeps CRLF line endings', (context) => {
  for (const content of [
    '{\r\n  "theme": "One Light"\r\n}\r\n',
    '{\r\n  "auto_update_extensions": {\r\n    "html": false\r\n  }\r\n}\r\n',
  ]) {
    const file = settingsFile(context, content);
    assert.deepEqual(disableZedAutoUpdate(file, 'loadwise'), { status: 'written' });
    const written = fs.readFileSync(file, 'utf8');
    assert.doesNotMatch(written, /[^\r]\n/, written);
    assert.match(JSON.stringify(parseJsonc(file)), /"auto_update_extensions":\{[^}]*"loadwise":false/);
  }
});

test('Zed auto-update opt-out leaves files it cannot merge safely untouched', (context) => {
  for (const [content, reason] of [
    ['{ "theme": ', /could not be parsed/],
    ['[]', /settings object/],
    ['{ "auto_update_extensions": true }', /not an object/],
    ['{ "auto_update_extensions": { "loadwise": true } }', /already sets "loadwise"/],
  ] as const) {
    const file = settingsFile(context, content);
    const result = disableZedAutoUpdate(file, 'loadwise');
    assert.equal(result.status, 'manual');
    assert.match(result.status === 'manual' ? result.reason : '', reason);
    assert.equal(fs.readFileSync(file, 'utf8'), content);
  }
});
