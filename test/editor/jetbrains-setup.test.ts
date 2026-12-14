import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { writeJetBrainsTemplate } from '../../lib/editor/jetbrains-setup.js';
import { tempDirectory } from '../shared/temp-project.js';

test('JetBrains setup writes an importable template with quoted paths and portable file patterns', (context) => {
  const root = tempDirectory(context, 'loadwise-jetbrains-');
  const directory = path.join(root, 'IDE data', 'loadwise');
  const exe = path.join(root, 'Node runtime', 'node');
  const cli = path.join(root, 'Loadwise server', 'bin', 'loadwise.js');
  const filename = path.join(directory, 'template.json');
  writeJetBrainsTemplate(directory, exe, cli);
  const content = fs.readFileSync(filename, 'utf8');
  const template = JSON.parse(content);
  assert.equal(template.id, 'loadwise');
  assert.equal(
    template.programArgs.default,
    `"${exe.split(path.sep).join('/')}" "${cli.split(path.sep).join('/')}" lsp --stdio`,
  );
  const mappings = template.fileTypeMappings.flatMap(
    (mapping: { fileType: { patterns: string[] }; languageId: string }) =>
      mapping.fileType.patterns.map((pattern) => [pattern, mapping.languageId]),
  );
  const byPattern = new Map(mappings);
  assert.equal(byPattern.size, mappings.length);
  assert.equal(byPattern.get('*.tsx'), 'typescriptreact');
  assert.equal(byPattern.get('*.cs'), 'csharp');
  assert.equal(byPattern.get('*.rs'), 'rust');
  assert.equal(byPattern.get('*.sql'), 'sql');
  assert.equal(byPattern.get('*.prisma'), 'prisma');
  assert.equal(byPattern.get('*.astro'), 'astro');
  assert.equal(byPattern.get('*.yml'), 'yaml');
  assert.equal(byPattern.get('Dockerfile'), 'dockerfile');
  writeJetBrainsTemplate(directory, exe, cli);
  assert.equal(fs.readFileSync(filename, 'utf8'), content);
});
