import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../temp-project.js';
import type { TestContext } from 'node:test';
import { prepareReviewRequest } from '../../../lib/shared/agent/review-request.js';
import type { ReviewEvent } from '../../../lib/shared/types/review-event.js';
import { maxReportBytes } from '../../../lib/shared/agent/pending-review.js';

interface FixtureEvent extends ReviewEvent {
  directory: string;
  report: { findings: unknown[] };
}

async function fixture(context: TestContext) {
  const event: FixtureEvent = { version: 1, command: 'check', directory: '', report: { findings: [] } };
  const base = process.platform === 'win32' ? path.join(os.tmpdir(), 'AI-Work') : os.tmpdir();
  await fs.mkdir(base, { recursive: true });
  const root = createTempDirectory('loadwise-request-test-', base);
  const project = path.join(root, 'project');
  event.directory = project;
  const state = path.join(root, 'state');
  await Promise.all([fs.mkdir(project), fs.mkdir(state, { mode: 0o700 })]);
  const variable = process.platform === 'win32' ? 'LOCALAPPDATA' : 'TMPDIR';
  const previous = process.env[variable];
  process.env[variable] = state;
  context.after(() => {
    if (previous === undefined) delete process.env[variable];
    else process.env[variable] = previous;
    removeTempDirectory(root);
  });
  return {
    root,
    state,
    variable,
    event,
  };
}

test('a saved handoff keeps its exact data in a unique private report', async (context) => {
  const { state, event } = await fixture(context);
  event.report.findings.push({ message: 'Finding with original source text' });
  const [first, second] = await Promise.all([prepareReviewRequest(event), prepareReviewRequest(event)]);
  assert.notEqual(first.file, second.file);
  assert.equal(path.dirname(path.dirname(first.file)), await fs.realpath(state));
  assert.deepEqual(JSON.parse(await fs.readFile(first.file, 'utf8')), event);
  assert.deepEqual(await fs.readdir(event.directory), []);
  if (process.getuid) {
    assert.equal((await fs.stat(first.file)).mode & 0o077, 0);
    assert.equal((await fs.stat(path.dirname(first.file))).mode & 0o077, 0);
  }
});

test('invalid and oversized reports create no private files', async (context) => {
  const { state, event } = await fixture(context);
  await assert.rejects(prepareReviewRequest({ ...event, command: 'other' }), /Invalid/);
  await assert.rejects(prepareReviewRequest({ ...event, report: [] }), /Invalid/);
  await assert.rejects(prepareReviewRequest({ ...event, directory: event.directory + '\0' }), /Invalid/);
  await assert.rejects(prepareReviewRequest({ ...event, directory: event.directory + '/child/..' }), /Invalid/);
  event.report.findings.push('x'.repeat(maxReportBytes));
  await assert.rejects(prepareReviewRequest(event), /size limit/);
  assert.deepEqual(await fs.readdir(state), []);
});

test('a project-relative storage location or a redirected storage directory cannot receive a report', async (context) => {
  const { root, state, variable, event } = await fixture(context);
  process.env[variable] = event.directory;
  await assert.rejects(prepareReviewRequest(event), /outside the project/);
  const nested = path.join(event.directory, 'src');
  await fs.mkdir(nested);
  await fs.writeFile(path.join(event.directory, 'package.json'), '{}');
  await assert.rejects(prepareReviewRequest({ ...event, directory: nested }), /outside the project/);
  const link = path.join(root, 'link');
  await fs.symlink(state, link, process.platform === 'win32' ? 'junction' : 'dir');
  process.env[variable] = link;
  await assert.rejects(prepareReviewRequest(event), /Linked Loadwise report base/);
  assert.deepEqual(await fs.readdir(state), []);
});
