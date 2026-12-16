import assert from 'node:assert/strict';
import test from 'node:test';
import { analyzeSource } from '../../../lib/maintainability/analysis/analyze-source.js';
import { sourceContext } from '../../../lib/maintainability/analysis/snapshot-context.js';
import { createResolver } from '../../../lib/maintainability/cli/inputs.js';
import { tempDirectory } from '../../shared/temp-project.js';

test('attributed JavaScript bundles keep contextual flow advice and duplicate evidence', (context) => {
  const root = tempDirectory(context, 'loadwise-bundle-');
  const padding = '// padding\n'.repeat(5000);
  const implementation = 'function render(value) { if (value) return 1; return 0; }';
  function analyze(file: string, header: string) {
    const text = [header, implementation, padding].join('\n');
    const result = analyzeSource(root, file, text, createResolver(root, [file]), {
      limits: { maxComplexity: 1, largeModuleLines: 600, largeClassMembers: 30, longParameterCount: 5 },
    });
    assert.equal(result.parseErrors, undefined);
    const flow = result.findings.find((finding) => finding.ruleId === 'high-branch-complexity');
    assert.ok(flow);
    const bundles = new Set(result.bundled ? [file] : []);
    assert.ok(result.duplicates);
    return sourceContext(flow, new Set(), new Set(), root, bundles);
  }
  const asset = '/** @author Contributor https://example.org */\nvar Engine = { VERSION: "2" };';
  const umd =
    '/** Widget v1.2.3 Copyright Authors @license MIT @link https://example.org */\nif (define.amd) module.exports = render;';
  assert.match(analyze('assets/library.js', asset) ?? '', /bundled library/);
  assert.match(analyze('debug/library.js', umd) ?? '', /bundled library/);
  assert.equal(analyze('src/app.js', asset), undefined);
  assert.equal(analyze('src/app.js', umd), undefined);
  assert.equal(analyze('debug/app.js', umd.replace('v1.2.3 Copyright Authors', '')), undefined);
  assert.equal(analyze('assets/app.js', '/** @license MIT */'), undefined);
});

test('bundle duplicates stay contextual only while fewer than two authored copies remain', () => {
  const bundles = new Set(['assets/widget.js']);
  const finding = {
    file: 'src/first.js',
    ruleId: 'duplicate-implementation',
    message: 'fixture',
    related: [{ file: 'assets/widget.js' }],
  };
  assert.match(sourceContext(finding, new Set(), new Set(), undefined, bundles) ?? '', /bundles/);
  finding.related.push({ file: 'src/second.js' });
  assert.equal(sourceContext(finding, new Set(), new Set(), undefined, bundles), undefined);
});
