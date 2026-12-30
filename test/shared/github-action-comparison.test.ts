import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { comparisonArgs, omittedFindingCount } from '../../lib/shared/reporting/action-comparison.js';
import { tempDirectory } from './temp-project.js';

const unavailableCommit = '1'.repeat(40);
const zeroCommit = '0'.repeat(40);
const knownCommit = 'a'.repeat(40);

function compare(directory: string, env: NodeJS.ProcessEnv, shallow = false, holdsBase = false) {
  const warnings: string[] = [];
  const errors: string[] = [];
  const requestedBases: string[] = [];
  const args = comparisonArgs(
    directory,
    { LOADWISE_CHANGED_ONLY: 'true', LOADWISE_CHECKERS: 'rel', ...env },
    {
      logger: {
        warn: (message: string) => {
          warnings.push(message);
        },
        error: (message: string) => {
          errors.push(message);
        },
      },
      resolveBase: (base) => {
        requestedBases.push(base);
        if (base === unavailableCommit) throw new Error('Unresolved commit');
        return base;
      },
      isShallow: () => shallow,
      holdsBase: () => holdsBase,
    },
  );
  return { ...args, warnings, errors, requestedBases };
}

function event(directory: string, name: string, payload: unknown): NodeJS.ProcessEnv {
  const filename = path.join(fs.mkdtempSync(path.join(directory, 'event-')), 'event.json');
  fs.writeFileSync(filename, JSON.stringify(payload));
  return { GITHUB_EVENT_NAME: name, GITHUB_EVENT_PATH: filename };
}

test('a successful comparison needs no shallow-checkout diagnostic probe', () => {
  let shallowProbes = 0;
  const result = comparisonArgs(
    '.',
    { GITHUB_EVENT_NAME: 'pull_request', LOADWISE_BASE_SHA: knownCommit },
    {
      resolveBase: (base) => base,
      holdsBase: () => false,
      isShallow: () => {
        shallowProbes++;
        return false;
      },
    },
  );
  assert.deepEqual(result, { flags: ['--changed-since', knownCommit], incomplete: false });
  assert.equal(shallowProbes, 0);
});

test('changed-only reads the base field for each GitHub event and accepts explicit bases', (context) => {
  const project = tempDirectory(context);
  const base = knownCommit;
  const expected = {
    flags: ['--changed-since', base],
    incomplete: false,
    warnings: [],
    errors: [],
    requestedBases: [base],
  };
  for (const trigger of ['pull_request', 'pull_request_target']) {
    assert.deepEqual(compare(project, event(project, trigger, { pull_request: { base: { sha: base } } })), expected);
  }
  assert.deepEqual(compare(project, event(project, 'push', { before: base })), expected);
  assert.deepEqual(compare(project, event(project, 'merge_group', { merge_group: { base_sha: base } })), expected);
  assert.deepEqual(compare(project, { GITHUB_EVENT_NAME: 'workflow_dispatch', LOADWISE_BASE_SHA: base }), expected);
});

test('pushes with missing or unusable history get a full scan', (context) => {
  const project = tempDirectory(context);
  for (const candidate of ['', zeroCommit, unavailableCommit, 'malformed']) {
    const result = compare(project, event(project, 'push', { before: candidate }));
    assert.deepEqual(result.flags, []);
    assert.equal(result.incomplete, false);
    assert.deepEqual(result.errors, []);
    assert.deepEqual(result.requestedBases, candidate === unavailableCommit ? [unavailableCommit] : []);
    assert.match(result.warnings.join('\n'), /no usable base commit; running a full scan/);
    assert.doesNotMatch(result.warnings.join('\n'), /malformed/);
  }
});

test('missing required bases remain incomplete for reliability at different fail-on thresholds', (context) => {
  const project = tempDirectory(context);
  const base = knownCommit;
  const payload = event(project, 'pull_request', { pull_request: { base: { sha: unavailableCommit } } });
  const zeroPull = event(project, 'pull_request', { pull_request: { base: { sha: zeroCommit } } });
  const invalidEvent = path.join(project, 'malformed.json');
  fs.writeFileSync(invalidEvent, '{');
  for (const [options, expected] of [
    [payload, 'pull request base commit'],
    [{ ...payload, LOADWISE_FAIL_ON: 'all' }, 'pull request base commit'],
    [zeroPull, 'pull request base commit'],
    [
      { GITHUB_EVENT_NAME: 'pull_request', GITHUB_EVENT_PATH: invalidEvent, LOADWISE_FAIL_ON: 'all' },
      'pull request base commit',
    ],
    [
      { GITHUB_EVENT_NAME: 'pull_request_target', GITHUB_EVENT_PATH: path.join(project, 'absent.json') },
      'pull request base commit',
    ],
    [
      {
        ...event(project, 'pull_request', { pull_request: { base: { sha: base } } }),
        LOADWISE_BASE_SHA: unavailableCommit,
      },
      'base-sha override',
    ],
    [
      { GITHUB_EVENT_NAME: 'workflow_dispatch', LOADWISE_BASE_SHA: unavailableCommit, LOADWISE_FAIL_ON: 'all' },
      'base-sha override',
    ],
    [{ GITHUB_EVENT_NAME: 'workflow_dispatch', LOADWISE_BASE_SHA: zeroCommit }, 'base-sha override'],
  ] as const) {
    const result = compare(project, options);
    assert.deepEqual(result.flags, []);
    assert.equal(result.incomplete, true);
    assert.match(result.warnings.join('\n'), /no usable base commit; running a full scan/);
    assert.equal(result.errors.length, 1);
    assert.ok(result.errors[0].includes(expected), result.errors[0]);
    assert.match(result.errors[0], /changed-only scan is incomplete/);
  }
});

test('an unavailable comparison follows the explicit config and skip selection', (context) => {
  const project = tempDirectory(context);
  const opts = { LOADWISE_BASE_SHA: unavailableCommit, LOADWISE_CHECKERS: '', LOADWISE_CONFIG: 'scan config.json' };
  fs.writeFileSync(path.join(project, opts.LOADWISE_CONFIG), '{"checkers":["rel"]}');
  const selected = compare(project, opts);
  assert.equal(selected.incomplete, true);
  assert.match(selected.errors.join('\n'), /changed-only scan is incomplete/);
  const skipped = compare(project, { ...opts, LOADWISE_SKIP: 'rel,maint,sec,a11y' });
  assert.equal(skipped.incomplete, false);
  assert.deepEqual(skipped.errors, []);
});

test('a pull request gates on its changed lines by default and other events on the whole project', (context) => {
  const project = tempDirectory(context);
  const unset = { LOADWISE_CHANGED_ONLY: '' };
  const pullRequest = event(project, 'pull_request', { pull_request: { base: { sha: knownCommit } } });
  assert.deepEqual(compare(project, { ...unset, ...pullRequest }).flags, ['--changed-since', knownCommit]);
  assert.deepEqual(compare(project, { ...unset, ...pullRequest, LOADWISE_SCOPE: 'auto' }).flags, [
    '--changed-since',
    knownCommit,
  ]);
  const push = event(project, 'push', { before: knownCommit });
  assert.deepEqual(compare(project, { ...unset, ...push }), {
    flags: [],
    incomplete: false,
    warnings: [],
    errors: [],
    requestedBases: [],
  });
  assert.deepEqual(compare(project, { ...unset, ...push, LOADWISE_SCOPE: 'changed' }).flags, [
    '--changed-since',
    knownCommit,
  ]);
});

test('scope all and changed-only false keep gating on every finding in pull requests', (context) => {
  const project = tempDirectory(context);
  const pullRequest = event(project, 'pull_request', { pull_request: { base: { sha: knownCommit } } });
  for (const choice of [
    { LOADWISE_SCOPE: 'all', LOADWISE_CHANGED_ONLY: '' },
    { LOADWISE_SCOPE: 'auto', LOADWISE_CHANGED_ONLY: 'false' },
    { LOADWISE_CHANGED_ONLY: 'false' },
  ]) {
    const result = compare(project, { ...pullRequest, ...choice });
    assert.deepEqual(result.flags, []);
    assert.deepEqual(result.requestedBases, []);
  }
});

test('the default pull request scope falls back to a full scan with a shallow-clone message instead of failing', (context) => {
  const project = tempDirectory(context);
  const unusable = event(project, 'pull_request', { pull_request: { base: { sha: unavailableCommit } } });
  const shallow = compare(project, { LOADWISE_CHANGED_ONLY: '', ...unusable }, true);
  assert.deepEqual(shallow.flags, []);
  assert.equal(shallow.incomplete, false);
  assert.deepEqual(shallow.errors, []);
  assert.match(shallow.warnings.join('\n'), /checkout is shallow.*gates on every finding.*fetch-depth: 0/);
  const missing = compare(project, { LOADWISE_CHANGED_ONLY: '', ...unusable });
  assert.equal(missing.incomplete, false);
  assert.match(missing.warnings.join('\n'), /no usable base commit; running a full scan/);
});

test('an explicit changed scope on a shallow checkout names the shallow clone and stays incomplete for reliability', (context) => {
  const project = tempDirectory(context);
  const unusable = event(project, 'pull_request', { pull_request: { base: { sha: unavailableCommit } } });
  const result = compare(project, { LOADWISE_CHANGED_ONLY: '', LOADWISE_SCOPE: 'changed', ...unusable }, true);
  assert.equal(result.incomplete, true);
  assert.match(result.warnings.join('\n'), /checkout is shallow/);
  assert.match(result.errors.join('\n'), /changed-only scan is incomplete/);
});

test('a pull_request_target checkout that holds the base falls back to a full scan instead of passing an empty diff', (context) => {
  const project = tempDirectory(context);
  const target = event(project, 'pull_request_target', { pull_request: { base: { sha: knownCommit } } });
  const implicit = compare(project, { LOADWISE_CHANGED_ONLY: '', ...target }, false, true);
  assert.deepEqual(implicit.flags, []);
  assert.equal(implicit.incomplete, false);
  assert.match(implicit.warnings.join('\n'), /checkout holds the pull request base.*gates on every finding/);
  const explicit = compare(project, { LOADWISE_SCOPE: 'changed', ...target }, false, true);
  assert.deepEqual(explicit.flags, []);
  assert.equal(explicit.incomplete, true);
  const head = compare(project, { LOADWISE_CHANGED_ONLY: '', ...target });
  assert.deepEqual(head.flags, ['--changed-since', knownCommit]);
});

test('the default pull request scope still fails for an explicit unavailable base-sha or a contract gate', (context) => {
  const project = tempDirectory(context);
  const pullRequest = event(project, 'pull_request', { pull_request: { base: { sha: knownCommit } } });
  const explicitBase = compare(project, {
    LOADWISE_CHANGED_ONLY: '',
    LOADWISE_SCOPE: 'auto',
    LOADWISE_FAIL_ON: 'contract',
    LOADWISE_BASE_SHA: unavailableCommit,
    ...pullRequest,
  });
  assert.deepEqual(explicitBase.flags, []);
  assert.equal(explicitBase.incomplete, true);
  assert.match(explicitBase.errors.join('\n'), /contract-gated scan is incomplete/);
  const overrideOnly = compare(project, {
    LOADWISE_CHANGED_ONLY: '',
    LOADWISE_BASE_SHA: unavailableCommit,
    ...pullRequest,
  });
  assert.equal(overrideOnly.incomplete, true);
  assert.match(overrideOnly.errors.join('\n'), /base-sha override/);
  const unusablePull = event(project, 'pull_request', { pull_request: { base: { sha: unavailableCommit } } });
  const contractGate = compare(project, { LOADWISE_CHANGED_ONLY: '', LOADWISE_FAIL_ON: 'contract', ...unusablePull });
  assert.equal(contractGate.incomplete, true);
});

test('an explicit base-sha does not hide a pull_request_target checkout of the base', (context) => {
  const project = tempDirectory(context);
  const target = event(project, 'pull_request_target', { pull_request: { base: { sha: knownCommit } } });
  const checkedBases: string[] = [];
  const compareWithBase = (baseSha: string) =>
    comparisonArgs(
      project,
      { LOADWISE_CHECKERS: 'rel', LOADWISE_BASE_SHA: baseSha, ...target },
      {
        logger: { warn: () => undefined, error: () => undefined },
        resolveBase: (base) => base,
        isShallow: () => false,
        holdsBase: (base) => {
          checkedBases.push(base);
          return base === knownCommit;
        },
      },
    );
  assert.deepEqual(compareWithBase(knownCommit), { flags: [], incomplete: true });
  // The checkout is tested against the pull request's own base, not the override.
  assert.deepEqual(compareWithBase('b'.repeat(40)), { flags: [], incomplete: true });
  assert.deepEqual(checkedBases, [knownCommit, knownCommit]);
});

test('count-existing matches findings by identity instead of subtracting totals', () => {
  const finding = (ruleId: string, line: number) => ({ ruleId, file: 'src/a.ts', line, message: ruleId });
  const removedOperation = { ruleId: 'api-operation-removed', file: 'openapi.yaml', line: 3, message: 'removed' };
  const existing = finding('floating-promise', 10);
  const gated = [{ pillar: 'reliability' as const, root: '.', report: { findings: [removedOperation] } }];
  const full = [{ pillar: 'reliability' as const, root: '.', report: { findings: [existing] } }];
  assert.equal(omittedFindingCount(gated, full), 1);
  const changed = finding('floating-promise', 20);
  const gatedChanged = [{ pillar: 'reliability' as const, root: '.', report: { findings: [changed] } }];
  const fullBoth = [{ pillar: 'reliability' as const, root: '.', report: { findings: [changed, existing] } }];
  assert.equal(omittedFindingCount(gatedChanged, fullBoth), 1);
  assert.equal(omittedFindingCount(fullBoth, fullBoth), 0);
});
