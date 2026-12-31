import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import { nativeOnly } from '../shared/optional-ast-grep.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

function fixture(context: TestContext, files: FileMap): string {
  const directory = tempDirectory(context, 'loadwise perf polyglot v2 ');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  for (const [name, content] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), content);
  return directory;
}

const perfRulesDir = packagePath('polyglot/performance/rules');
const expectedNewRules: Record<string, readonly string[]> = {
  'python.yml': ['python-n-plus-one-orm-loop', 'python-unbounded-comprehension'],
  'go.yml': ['go-sql-query-in-loop', 'go-string-concat-in-loop'],
  'java.yml': ['java-string-concat-in-loop', 'java-jdbc-query-in-loop'],
  'csharp.yml': ['csharp-string-concat-in-loop'],
  'rust.yml': ['rust-clone-in-loop', 'rust-format-in-loop'],
};

test('csharp-async-void lives in the reliability polyglot rules only', () => {
  const reliabilityRules = packagePath('polyglot/reliability/rules/csharp.yml');
  assert.ok(fs.readFileSync(reliabilityRules, 'utf8').includes('id: csharp-async-void'));
  assert.ok(!fs.readFileSync(path.join(perfRulesDir, 'csharp.yml'), 'utf8').includes('id: csharp-async-void'));
});

test('performance polyglot rule YAML files contain all Phase 5 rule IDs', () => {
  for (const [file, ruleIds] of Object.entries(expectedNewRules)) {
    const content = fs.readFileSync(path.join(perfRulesDir, file), 'utf8');
    for (const id of ruleIds) {
      assert.ok(content.includes(`id: ${id}`), `Expected ${id} in ${file}`);
    }
  }
});

test('standalone Ruby and PHP packs require a visible ORM model and a loop key', nativeOnly, (context) => {
  const directory = fixture(context, {
    'orders.rb': `class Order < ActiveRecord::Base
end
def load(ids, memory, fixed)
  ids.each do |id|
    Order.find(id)
    Order.find_by(order_id: id)
    Order.find(fixed)
    memory.find { |row| row.id == id }
  end
  Order.find(ids.first)
end`,
    'orders.php': `<?php
use Illuminate\\Database\\Eloquent\\Model as EloquentRecord;
class Order extends EloquentRecord {}
class Memory { public static function find($id) {} }
function load($ids, $cache, $fixed) {
  foreach ($ids as $id) {
    Order::find($id);
    Order::find($fixed);
    Memory::find($id);
    $cache->find($id);
  }
  Order::find($ids[0]);
}`,
  });
  const cli = spawnSync(
    process.execPath,
    [packagePath('dist/bin/loadwise.js'), 'perf', 'polyglot', 'orders.php', 'orders.rb', '--json'],
    {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0' },
    },
  );
  assert.equal(cli.status, 1, cli.stderr);
  const report: { scannedFiles: number; findings: { file: string; line: number; ruleId: string }[] } = JSON.parse(
    cli.stdout,
  );
  assert.equal(report.scannedFiles, 2);
  assert.deepEqual(
    report.findings.map(({ file, line, ruleId }) => [path.basename(file), line, ruleId]),
    [
      ['orders.php', 7, 'php-eloquent-query-in-loop'],
      ['orders.rb', 5, 'ruby-active-record-query-in-loop'],
      ['orders.rb', 6, 'ruby-active-record-query-in-loop'],
    ],
  );
});
