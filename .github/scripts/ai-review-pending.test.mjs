import assert from 'node:assert/strict';
import test from 'node:test';
import { pendingReviews } from './ai-review-pending.mjs';
import { renderState } from './ai-review-rotation.mjs';

const repository = 'sample/project';
const sha = 'a'.repeat(40);
const head = { sha, repo: { full_name: repository } };
const pull = { number: 1, state: 'open', head };
const saved = { sha, startedAt: '2026-01-01T00:00:00Z', status: 'running', attempts: [] };
const marker = { user: { login: 'github-actions[bot]' }, body: renderState(saved) };

test('a sweep resumes only a running rotation from the current commit, even after a missed deadline', async () => {
  const comments = new Map([
    [1, [marker]],
    [2, [{ ...marker, user: { login: 'somebody' } }]],
    [3, [{ ...marker, body: renderState({ ...saved, status: 'deferred' }) }]],
    [4, [marker]],
    [5, []],
    [6, [{ ...marker, body: marker.body.slice(0, 40) }]],
  ]);
  const pulls = Array.from(comments.keys(), (number) => ({ ...pull, number }));
  pulls[3].head = { ...head, sha: 'b'.repeat(40) };
  const client = {
    listOpenPulls: async () => [
      ...pulls,
      { ...pull, number: 7, draft: true },
      { ...pull, number: 8, head: { ...head, repo: null } },
      { ...pull, number: 9, head: { ...head, repo: { full_name: 'fork/project' } } },
      { ...pull, number: 10, user: { type: 'Bot', login: 'other[bot]' } },
    ],
    listIssueComments: async (number) => {
      assert.ok(comments.has(number));
      return comments.get(number);
    },
  };
  assert.deepEqual(await pendingReviews(client, repository), [{ number: 1, sha }]);
});

test('an empty queue reads no comments and a failed lookup is not treated as empty', async () => {
  assert.deepEqual(await pendingReviews({ listOpenPulls: async () => [] }, repository), []);
  await assert.rejects(
    pendingReviews(
      {
        listOpenPulls: async () => [pull],
        listIssueComments: async () => {
          throw new Error('lookup failed');
        },
      },
      repository,
    ),
    /lookup failed/,
  );
});
