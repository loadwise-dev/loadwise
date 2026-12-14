import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../../shared/temp-project.js';
import { scan } from '../../../lib/maintainability/scan.js';
import { defaultLimits } from '../../../lib/maintainability/quality/limits.js';
import type { MaintainabilityPolicy } from '../../../lib/maintainability/types/policy.js';
import type { FileMap } from '../../types/project-files.js';

const policy: MaintainabilityPolicy = { exclude: [], boundaries: [], placement: [], limits: defaultLimits };

async function scanFindings(files: FileMap, scanned = '.') {
  const root = createTempDirectory('maint-mocha-');
  try {
    for (const [name, text] of Object.entries(files)) {
      fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
      fs.writeFileSync(path.join(root, name), text);
    }
    const report = await scan(path.join(root, scanned), policy);
    return report.findings
      .filter((finding) => /^unused-export$|^unreferenced-file$/.test(finding.ruleId))
      .map((finding) => `${finding.ruleId} ${finding.file}`)
      .sort();
  } finally {
    removeTempDirectory(root);
  }
}

test('mocha spec globs, folders and loaded files in package.json scripts are entry points', async () => {
  const findings = await scanFindings({
    'package.json': JSON.stringify({
      main: 'src/index.js',
      scripts: { test: 'nyc mocha --recursive "checks/**/*.js" --require setup/hook.js --timeout 5000 suites' },
    }),
    'src/index.js': 'module.exports = 1;',
    'checks/deep/one.js': 'it("a", () => {});',
    'setup/hook.js': 'global.ready = true;',
    'suites/two.js': 'it("b", () => {});',
    'src/orphan.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('Mocha YAML spec exclusions apply to the whole list', async () => {
  for (const extension of ['yml', 'yaml']) {
    const findings = await scanFindings({
      ['.mocharc.' + extension]: "spec:\n  - 'checks/**/*.js'\n  - '!checks/old/*.js'\n",
      'checks/new/active.js': 'run();',
      'checks/old/unused.js': 'run();',
    });
    assert.deepEqual(findings, ['unreferenced-file checks/old/unused.js']);
  }
});

test('a .mocharc.yml spec list and a package.json mocha spec folder are entry points', async () => {
  const findings = await scanFindings({
    'package.json': '{"main":"src/index.js","mocha":{"spec":"specs"}}',
    '.mocharc.yml': 'spec:\n  - checks/**/*.js\nrequire: setup/hook.js # loaded first\n',
    'src/index.js': 'module.exports = 1;',
    'checks/one.js': 'it("a", () => {});',
    'setup/hook.js': 'global.ready = true;',
    'specs/two.js': 'it("b", () => {});',
    'src/orphan.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('Mocha YAML keeps hashes in quoted and plain filenames while dropping comments', async () => {
  const findings = await scanFindings({
    'package.json': '{"main":"index.js"}',
    'index.js': 'module.exports = 1;',
    '.mocharc.yml': [
      'spec: # scripts',
      '  - "cases/with # space.js" # suite',
      "require: ['setup/#hook.js', setup/first#run.js] # hooks",
      'file: cases/plain#hash.js # extra',
    ].join('\n'),
    'cases/with # space.js': 'it("quoted", () => {});',
    'cases/plain#hash.js': 'it("plain", () => {});',
    'setup/#hook.js': 'global.ready = true;',
    'setup/first#run.js': 'global.loaded = true;',
    'src/orphan.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('files in a folder served by express.static are entry points', async () => {
  const findings = await scanFindings({
    'package.json': '{"main":"src/server.js"}',
    'src/server.js':
      'const express = require("express");\nconst path = require("path");\napp.use(express.static(path.join(__dirname, "assets")));',
    'src/assets/client.js': 'window.ready = true;',
    'src/orphan.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('a static folder reached through ".." segments is served too', async () => {
  const findings = await scanFindings({
    'package.json': '{"main":"src/server.js"}',
    'src/server.js':
      'const express = require("express");\nconst path = require("path");\napp.use(express.static(path.join(__dirname, "..", "public")));',
    'public/client.js': 'window.ready = true;',
    'src/orphan.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('aliases of a tsconfig above the scanned folder resolve through its extends chain', async () => {
  const findings = await scanFindings(
    {
      'tsconfig.json': '{"extends":"./tsconfig.base.json","include":["server"]}',
      'tsconfig.base.json': '{"compilerOptions":{"baseUrl":".","paths":{"@server/*":["server/*"]}}}',
      'server/package.json': '{"main":"index.ts"}',
      'server/index.ts': 'import { used } from "@server/utils/helper";\nconsole.log(used);',
      'server/utils/helper.ts': 'export const used = 1;\nexport const spare = 2;',
    },
    'server',
  );
  assert.deepEqual(findings, ['unused-export utils/helper.ts']);
});

test('a mocha require naming a literal file with brackets stays an entry point', async () => {
  const findings = await scanFindings({
    'package.json': JSON.stringify({ main: 'src/index.js', mocha: { require: ['./hooks/[register].js'] } }),
    'src/index.js': 'module.exports = 1;',
    'hooks/[register].js': 'global.ready = true;',
    'src/orphan.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('a bracketed mocha spec keeps both its glob matches and its source fallback', async () => {
  const findings = await scanFindings({
    'package.json': JSON.stringify({
      main: 'src/index.js',
      mocha: { require: ['./src/[ab].js', './hooks/[register].js'] },
    }),
    'src/index.js': 'module.exports = 1;',
    'src/a.js': 'module.exports = 2;',
    'src/[ab].ts': 'export const fallback = 1;',
    'hooks/[register].ts': 'global.ready = true;',
    'src/orphan.js': 'module.exports = 3;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('a wildcard spec with a literal bracket folder matches that folder and the class reading', async () => {
  const findings = await scanFindings({
    'package.json': JSON.stringify({
      main: 'src/index.js',
      mocha: { spec: ['src/app/[locale]/**/*.check.js'] },
    }),
    'src/index.js': 'module.exports = 1;',
    'src/app/[locale]/page/view.check.js': 'it("a", () => {});',
    'src/app/l/page/class.check.js': 'it("b", () => {});',
    'src/orphan.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, ['unreferenced-file src/orphan.js']);
});

test('a negated character class in a mocha exclusion does not cross directories', async () => {
  const findings = await scanFindings({
    'package.json': JSON.stringify({ main: 'src/index.js', mocha: { spec: ['src/foo/bar.js', '!src/foo[!a]bar.js'] } }),
    'src/index.js': 'module.exports = 1;',
    'src/foo/bar.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, []);
});

test('a negated character class in a mocha exclusion keeps a leading hyphen literal', async () => {
  const findings = await scanFindings({
    'package.json': JSON.stringify({
      main: 'src/index.js',
      mocha: { spec: ['src/foo-bar.js', '!src/foo[!-0]bar.js'] },
    }),
    'src/index.js': 'module.exports = 1;',
    'src/foo-bar.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, []);
});

test('a literal [!] in a mocha exclusion is not treated as a negated class', async () => {
  const findings = await scanFindings({
    'package.json': JSON.stringify({
      main: 'src/index.js',
      mocha: { spec: ['src/fooxbar.js', '!src/foo[!]bar.js'] },
    }),
    'src/index.js': 'module.exports = 1;',
    'src/fooxbar.js': 'module.exports = 2;',
  });
  assert.deepEqual(findings, []);
});
