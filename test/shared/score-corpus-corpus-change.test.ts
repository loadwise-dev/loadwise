import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { PILLARS } from '../../scripts/scorecard.js';
import { main, parseArgs } from '../../scripts/score-corpus.js';
import { tempDirectory, type CleanupContext } from './temp-project.js';

test('--reviewed-corpus-change only promotes', () => {
  assert.throws(() => parseArgs(['--from', 'x', '--reviewed-corpus-change']), /requires --write-scores/);
  assert.equal(
    parseArgs(['--from', 'x', '--write-scores', '--reviewed-corpus-change'])['reviewed-corpus-change'],
    true,
  );
});

async function strictFailures(context: CleanupContext, argv: string[], baseline: unknown): Promise<string[]> {
  const directory = tempDirectory(context, 'corpus-change-');
  for (const [pillar, section] of Object.entries(PILLARS))
    fs.writeFileSync(path.join(directory, `NodeGoat.${pillar}.json`), JSON.stringify({ [section]: { findings: [] } }));
  const scores = path.join(directory, 'scores.json');
  const original = JSON.stringify(baseline);
  fs.writeFileSync(scores, original);
  const lines: string[] = [];
  const log = console.log;
  const error = console.error;
  console.log = (message: string) => lines.push(String(message));
  console.error = () => {};
  try {
    assert.equal(await main(['--from', directory, '--repos', 'NodeGoat', '--json', ...argv], scores), 1);
  } finally {
    console.log = log;
    console.error = error;
  }
  assert.equal(fs.readFileSync(scores, 'utf8'), original);
  return JSON.parse(lines.join('\n')).strictFailures;
}

const baseline = {
  scanned: [],
  rules: {},
  labels: {},
  labelDigest: 'older labels',
  provenance: { commit: 'baseline-build', manifestDigest: 'older manifest', engines: {} },
};

test('a changed corpus points to the reviewed procedure instead of passing', async (context) => {
  const failures = await strictFailures(context, ['--strict'], baseline);
  assert.ok(
    failures.some((failure) => failure.startsWith('The pinned manifest changed. Follow "Changing the corpus"')),
  );
  assert.ok(failures.some((failure) => failure.includes('label digest') && failure.includes('bench/corpus/README.md')));
});

test('--reviewed-corpus-change waives the corpus digests only for the baseline build', async (context) => {
  const failures = await strictFailures(context, ['--write-scores', '--reviewed-corpus-change'], baseline);
  assert.ok(
    failures.some((failure) => failure.includes('re-establishes the baseline with the build that produced it')),
  );
  assert.ok(!failures.some((failure) => failure.startsWith('The pinned manifest changed')));
  assert.ok(!failures.some((failure) => failure.includes('label digest')));
});

test('a run that scores nothing fails without --strict', async (context) => {
  const directory = tempDirectory(context, 'corpus-nothing-');
  const error = console.error;
  const log = console.log;
  console.log = () => {};
  console.error = () => {};
  try {
    const args = ['--from', directory, '--repos', 'NodeGoat', '--allow-partial', '--json'];
    assert.equal(await main(args, path.join(directory, 'scores.json')), 1);
  } finally {
    console.error = error;
    console.log = log;
  }
});
