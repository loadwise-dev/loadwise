import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { relatedOf } from '../../types/finding-related.js';
import { lint } from '../helpers.js';
import { packagePath } from '../../../lib/shared/package-root.js';

// Shared with TestServiceMethodMatchesJSUnionOrder in
// engine/internal/rules/perf/ormormloop/service_call_resolution_test.go. The checker reports
// the method of the union member whose method type was created first, so the order of
// earlier lookups decides, not the import or declaration order. `js` is the reported
// first related site of each service-query-in-loop finding.
interface UnionOrderCase {
  name: string;
  files: Record<string, string>;
  main: string;
  js: string[];
}

const cases: UnionOrderCase[] = JSON.parse(
  fs.readFileSync(packagePath('engine/internal/rules/perf/ormormloop/testdata/service-union-order.json'), 'utf8'),
);
const typeorm = { 'node_modules/typeorm/index.d.ts': 'export declare class Runner { query(sql: string): void }' };

for (const { name, files, main, js } of cases) {
  test(`service query locations follow the union method order: ${name}`, () => {
    const sites = lint(main, { ...typeorm, ...files })
      .filter((finding) => finding.ruleId === 'service-query-in-loop')
      .map((finding) => {
        const [site] = relatedOf(finding);
        assert.ok(site);
        return `${site.file.split(/[/\\]/).pop()}:${site.line}`;
      });
    assert.deepEqual(sites, js);
  });
}
