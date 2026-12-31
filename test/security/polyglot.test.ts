import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';
import { withReviewFirstOptIn } from '../shared/show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

function fixture(context: TestContext, files: FileMap): string {
  return optedInProject(context, files, { isolate: false, prefix: 'loadwise sec polyglot ' });
}

const securityRuleRoot = packagePath('polyglot/security');

const expectedRulesByLanguage: Record<string, readonly string[]> = {
  'python.yml': [
    'python-insecure-deserialization',
    'python-unsafe-yaml-load',
    'python-subprocess-shell-true',
    'python-requests-tls-verify-disabled',
  ],
  'go.yml': ['go-exec-command-shell', 'go-sql-sprintf-injection', 'go-tls-insecure-skip-verify'],
  'java.yml': ['java-runtime-exec', 'java-sql-string-concat'],
  'csharp.yml': ['csharp-process-start', 'csharp-ef-from-sql-raw'],
  'rust.yml': ['rust-command-shell', 'rust-unsafe-raw-pointer-deref', 'rust-reqwest-danger-accept-invalid-certs'],
};

test('security polyglot sgconfig.yml and rule YAML files exist with expected rule IDs', () => {
  const sgconfig = fs.readFileSync(path.join(securityRuleRoot, 'sgconfig.yml'), 'utf8');
  assert.match(sgconfig, /ruleDirs:\s*\n\s*-\s*rules/);
  for (const [file, ruleIds] of Object.entries(expectedRulesByLanguage)) {
    const content = fs.readFileSync(path.join(securityRuleRoot, 'rules', file), 'utf8');
    for (const id of ruleIds) {
      assert.ok(content.includes(`id: ${id}`), `Expected ${id} in ${file}`);
    }
  }
});

test('loadwise sec polyglot CLI dispatches and outputs JSON findings', nativeOnly, (context) => {
  const directory = fixture(context, {
    'vuln.py': `import pickle
pickle.loads(payload)
`,
  });
  const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
  const child = spawnSync(process.execPath, [bin, 'sec', 'polyglot', directory, '--json'], {
    cwd: directory,
    encoding: 'utf8',
  });
  assert.equal(child.status, 1);
  const parsed = JSON.parse(child.stdout);
  assert.equal(parsed.scannedFiles, 1);
  assert.equal(parsed.findings.length, 1);
  assert.equal(parsed.findings[0].ruleId, 'python-insecure-deserialization');
});
