import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import test from 'node:test';
import { parse } from 'yaml';

import {
  REVIEWERS,
  TOTAL_BUDGET_MINUTES,
  createClient,
  enabledReviewers,
  evaluateReviewer,
  exitCodeFor,
  isEligible,
  nextReviewer,
  parseState,
  renderState,
  rotationOrder,
  runRotation,
  statusLine,
} from './ai-review-rotation.mjs';

const workflow = fs.readFileSync(new URL('../workflows/ai-review-rotation.yml', import.meta.url), 'utf8');
const ids = (reviewers) => reviewers.map((reviewer) => reviewer.id);
const START = Date.parse('2027-01-01T00:00:00Z');
const SHA = 'a'.repeat(40);
const NEXT_SHA = 'b'.repeat(40);

const emptyEvidence = () => ({ issueComments: [], reviews: [], checkRuns: [] });
const botComment = (login, body, at) => ({ user: { login }, body, created_at: at, updated_at: at });
const isoAfter = (milliseconds) => new Date(START + milliseconds).toISOString();

test('the active reviewers exclude cubic, Qodo and Greptile', () => {
  assert.deepEqual(ids(REVIEWERS), ['coderabbit', 'qodo', 'cubic', 'sourcery', 'revix', 'greptile']);
  assert.equal(REVIEWERS.find((reviewer) => reviewer.id === 'qodo').enabled, false);
  assert.equal(REVIEWERS.find((reviewer) => reviewer.id === 'cubic').enabled, false);
  assert.equal(REVIEWERS.find((reviewer) => reviewer.id === 'greptile').enabled, false);
  assert.deepEqual(ids(enabledReviewers()), ['coderabbit', 'sourcery', 'revix']);
});

test('the first reviewer rotates with the PR number over the enabled reviewers', () => {
  assert.deepEqual(ids(rotationOrder(1200)), ['coderabbit', 'sourcery', 'revix']);
  assert.deepEqual(ids(rotationOrder(1201)), ['sourcery', 'revix', 'coderabbit']);
  assert.deepEqual(ids(rotationOrder(1202)), ['revix', 'coderabbit', 'sourcery']);
  const withGreptile = REVIEWERS.map((reviewer) =>
    reviewer.id === 'greptile' ? { ...reviewer, enabled: true } : reviewer,
  );
  assert.deepEqual(ids(rotationOrder(1202, withGreptile)), ['revix', 'greptile', 'coderabbit', 'sourcery']);
  assert.deepEqual(rotationOrder(5, []), []);
});

test('fallback walks the rotation, wraps around and ends after every reviewer was asked', () => {
  const asked = [];
  for (let step = 0; step < enabledReviewers().length; step += 1) {
    const next = nextReviewer(
      1202,
      asked.map((id) => ({ id })),
    );
    asked.push(next.id);
  }
  assert.deepEqual(asked, ['revix', 'coderabbit', 'sourcery']);
  assert.equal(
    nextReviewer(
      1202,
      asked.map((id) => ({ id })),
    ),
    undefined,
  );
});

test('drafts, closed pull requests and unlisted bot authors are not eligible', () => {
  const pull = { state: 'open', draft: false, user: { login: 'IbrahimHafez1', type: 'User' } };
  assert.equal(isEligible(pull), true);
  assert.equal(isEligible({ ...pull, draft: true }), false);
  assert.equal(isEligible({ ...pull, state: 'closed' }), false);
  assert.equal(isEligible({ ...pull, user: { login: 'some-app[bot]', type: 'User' } }), false);
  assert.equal(isEligible({ ...pull, user: { login: 'renovate[bot]', type: 'Bot' } }), false);
});

test('pull requests from an allowlisted bot author are eligible', () => {
  const pull = { state: 'open', draft: false, user: { login: 'mintlify[bot]', type: 'Bot' } };
  assert.equal(isEligible(pull), true);
  assert.equal(isEligible({ ...pull, draft: true }), false);
});

const reviewer = (id) => REVIEWERS.find((candidate) => candidate.id === id);
// Keep the original reviewer order in scenarios that exercise Qodo and old cubic review records.
const SCENARIO_REVIEWERS = REVIEWERS.filter((candidate) => candidate.id !== 'revix').map((candidate) =>
  candidate.id === 'qodo' || candidate.id === 'cubic' ? { ...candidate, enabled: true } : candidate,
);
// Qodo's review comment links the commit it reviewed in a hidden HTML comment.
const qodoCommitLink = (sha) => `<!-- https://github.com/loadwise-dev/loadwise/commit/${sha} -->`;

test('Revix distinguishes a completed review, cooldown notice and acknowledgement', () => {
  const revix = reviewer('revix');
  const login = 'revix-ai-review[bot]';
  const submittedAt = isoAfter(1000);
  assert.deepEqual(revix.trigger, { kind: 'comment', body: '@revix-ai-review review' });
  const submittedReview = (body) => ({
    ...emptyEvidence(),
    reviews: [{ user: { login }, state: 'COMMENTED', submitted_at: submittedAt, body }],
  });
  assert.equal(evaluateReviewer(revix, submittedReview('Review completed. No issues found.'), START, SHA), 'success');
  assert.equal(
    evaluateReviewer(
      revix,
      submittedReview('![](https://api.revix.ai/badges/free-quota-reached.svg)\n\nThis PR is in cooldown.'),
      START,
      SHA,
    ),
    'failed',
  );
  assert.equal(
    evaluateReviewer(
      revix,
      {
        ...emptyEvidence(),
        issueComments: [botComment(login, '<!-- revix:command-reply -->\nOn it — reviewing now.', submittedAt)],
      },
      START,
      SHA,
    ),
    'pending',
  );
});

test('Revix checks distinguish a successful review from an inconclusive check', () => {
  const check = (conclusion) => ({
    ...emptyEvidence(),
    checkRuns: [{ name: 'Revix Review', status: 'completed', conclusion, completed_at: isoAfter(1000) }],
  });
  assert.equal(evaluateReviewer(reviewer('revix'), check('success'), START, SHA), 'success');
  assert.equal(evaluateReviewer(reviewer('revix'), check('neutral'), START, SHA), 'pending');
  // A cooldown review takes precedence over a matching success check run.
  assert.equal(
    evaluateReviewer(
      reviewer('revix'),
      {
        ...check('success'),
        reviews: [
          {
            user: { login: 'revix-ai-review[bot]' },
            state: 'COMMENTED',
            submitted_at: isoAfter(1000),
            body: '![](https://api.revix.ai/badges/free-quota-reached.svg)\n\nCooldown.',
          },
        ],
      },
      START,
      SHA,
    ),
    'failed',
  );
});

test("evaluation recognises each reviewer's success and failure signals", () => {
  const since = START;
  const late = isoAfter(1000);

  assert.equal(evaluateReviewer(reviewer('coderabbit'), emptyEvidence(), since, SHA), 'pending');
  assert.equal(
    evaluateReviewer(
      reviewer('coderabbit'),
      {
        ...emptyEvidence(),
        checkRuns: [{ name: 'CodeRabbit', status: 'completed', conclusion: 'success', completed_at: late }],
      },
      since,
      SHA,
    ),
    'success',
  );
  assert.equal(
    evaluateReviewer(
      reviewer('coderabbit'),
      {
        ...emptyEvidence(),
        issueComments: [
          botComment(
            'coderabbitai[bot]',
            '> [!WARNING]\n> Rate limit exceeded. Next review available in 12 minutes.',
            late,
          ),
        ],
      },
      since,
      SHA,
    ),
    'failed',
  );
  assert.equal(
    evaluateReviewer(
      reviewer('coderabbit'),
      {
        ...emptyEvidence(),
        reviews: [
          { user: { login: 'coderabbitai[bot]' }, state: 'COMMENTED', submitted_at: late, body: 'Review summary' },
        ],
      },
      since,
      SHA,
    ),
    'success',
  );

  assert.equal(
    evaluateReviewer(
      reviewer('qodo'),
      {
        ...emptyEvidence(),
        issueComments: [
          botComment(
            'qodo-code-review[bot]',
            `<h3>Code Review by Qodo</h3> the rate limit handling is wrong
${qodoCommitLink(SHA)}`,
            late,
          ),
        ],
      },
      since,
      SHA,
    ),
    'success',
  );
  assert.equal(
    evaluateReviewer(
      reviewer('qodo'),
      {
        ...emptyEvidence(),
        issueComments: [botComment('qodo-code-review[bot]', 'You have reached your usage limit.', late)],
      },
      since,
      SHA,
    ),
    'failed',
  );
  assert.equal(
    evaluateReviewer(
      reviewer('qodo'),
      {
        ...emptyEvidence(),
        issueComments: [botComment('qodo-code-review[bot]', '### Qodo reviews are paused for this user.', late)],
      },
      since,
      SHA,
    ),
    'failed',
  );

  assert.equal(
    evaluateReviewer(
      reviewer('cubic'),
      {
        ...emptyEvidence(),
        issueComments: [
          botComment('cubic-dev-ai[bot]', 'cubic cannot start the review: the trial review limit was reached.', late),
        ],
      },
      since,
      SHA,
    ),
    'failed',
  );

  const sourceryCheck = (conclusion) => ({
    ...emptyEvidence(),
    checkRuns: [{ name: 'Sourcery review', status: 'completed', conclusion, completed_at: late }],
  });
  assert.equal(evaluateReviewer(reviewer('sourcery'), sourceryCheck('skipped'), since, SHA), 'failed');
  assert.equal(evaluateReviewer(reviewer('sourcery'), sourceryCheck('failure'), since, SHA), 'success');
  assert.equal(evaluateReviewer(reviewer('sourcery'), sourceryCheck('success'), since, SHA), 'success');
});

test('a review from the free open-source Qodo app counts as a Qodo review', () => {
  const evidence = {
    ...emptyEvidence(),
    issueComments: [
      botComment(
        'qodo-free-for-open-source-projects[bot]',
        `<h3>Code Review by Qodo</h3>
${qodoCommitLink(SHA)}`,
        isoAfter(1000),
      ),
    ],
  };
  assert.equal(evaluateReviewer(reviewer('qodo'), evidence, START, SHA), 'success');
});

test('a Qodo review comment counts only for the commit it links', () => {
  const qodoReview = (sha) => ({
    ...emptyEvidence(),
    issueComments: [
      botComment(
        'qodo-code-review[bot]',
        `<h3>Code Review by Qodo</h3>
${qodoCommitLink(sha)}`,
        isoAfter(1000),
      ),
    ],
  });
  assert.equal(evaluateReviewer(reviewer('qodo'), qodoReview(SHA), START, SHA), 'success');
  assert.equal(evaluateReviewer(reviewer('qodo'), qodoReview(SHA), START, NEXT_SHA), 'pending');
  assert.equal(
    evaluateReviewer(
      reviewer('qodo'),
      {
        ...emptyEvidence(),
        issueComments: [botComment('qodo-code-review[bot]', '<h3>Code Review by Qodo</h3>', isoAfter(1000))],
      },
      START,
      SHA,
    ),
    'pending',
  );
});

test('evidence from before the request, or from other authors, is ignored', () => {
  const evidence = {
    ...emptyEvidence(),
    issueComments: [
      botComment('coderabbitai[bot]', 'Rate limit exceeded', isoAfter(-600_000)),
      botComment('someone', 'Rate limit exceeded', isoAfter(1000)),
    ],
    reviews: [{ user: { login: 'coderabbitai[bot]' }, state: 'PENDING', submitted_at: isoAfter(1000) }],
  };
  assert.equal(evaluateReviewer(reviewer('coderabbit'), evidence, START, SHA), 'pending');
});

test('the state comment round-trips', () => {
  const state = {
    sha: SHA,
    startedAt: isoAfter(0),
    status: 'running',
    attempts: [{ id: 'qodo', since: isoAfter(0) }],
  };
  const body = renderState(state);
  assert.match(body, /^<!-- ai-review-rotation:v1 /);
  assert.match(body, /of commit aaaaaaa: waiting for Qodo/);
  assert.deepEqual(parseState(body), state);
});

test('a damaged state marker does not stop the next rotation', async () => {
  const body = '<!-- ai-review-rotation:v1 {broken} -->';
  assert.equal(parseState(body), undefined);
  assert.equal(parseState('<!-- ai-review-rotation:v1 {"attempts":[null]} -->'), undefined);
  const world = simulate({
    prNumber: 1202,
    existing: [{ id: 7, body, user: { login: 'github-actions[bot]' } }],
    behaviours: { cubic: succeeds('cubic') },
  });
  assert.equal((await world.run()).reviewedBy, 'cubic');
  assert.equal(world.comments.length, 1);
});

test('an invalid status or unconfigured running reviewer cannot block a fresh rotation', async () => {
  for (const marker of [
    { status: 'unknown', attempts: [] },
    { status: 'running', attempts: [{ id: 'revix', since: isoAfter(0) }] },
  ]) {
    const body = renderState({ sha: SHA, startedAt: isoAfter(0), ...marker });
    assert.equal(parseState(body, SCENARIO_REVIEWERS), undefined);
    const world = simulate({
      prNumber: 1202,
      existing: [{ id: 7, body, user: { login: 'github-actions[bot]' } }],
      behaviours: { cubic: succeeds('cubic') },
    });
    assert.equal((await world.run()).reviewedBy, 'cubic');
    assert.equal(world.comments.length, 1);
  }
});

test('comment lookup stops after the first page containing a new inline comment', async () => {
  const pages = [];
  const replies = Array.from({ length: 100 }, (_, index) => ({ id: index + 1, in_reply_to_id: 418 }));
  const client = createClient({
    token: 'test-token',
    repository: 'example/demo',
    fetchImplementation: async (url) => {
      const page = Number(new URL(url).searchParams.get('page'));
      pages.push(page);
      assert.ok(pages.length <= 2);
      return Response.json(page === 1 ? replies : [{ id: 101 }]);
    },
  });
  assert.equal(await client.hasTopLevelReviewComment(1, 42), true);
  assert.deepEqual(pages, [1, 2]);

  pages.length = 0;
  replies[15] = { id: 16 };
  assert.equal(await client.hasTopLevelReviewComment(1, 42), true);
  assert.deepEqual(pages, [1]);
});

test('an expired GitHub read reports its endpoint even while consuming the response body', async ({ mock }) => {
  const deadline = new AbortController();
  mock.method(AbortSignal, 'timeout', (milliseconds) => {
    assert.equal(milliseconds, 20_000);
    return deadline.signal;
  });
  const client = createClient({
    token: 'test-token',
    repository: 'example/demo',
    fetchImplementation: async (_url, { signal }) => {
      assert.equal(signal, deadline.signal);
      return {
        ok: true,
        status: 200,
        async json() {
          deadline.abort(new DOMException('Deadline elapsed', 'TimeoutError'));
          signal.throwIfAborted();
        },
      };
    },
  });
  await assert.rejects(client.getPull(1), /GET \/pulls\/1 timed out/);
});

// A fake GitHub: `script(reviewerId, minutesSinceRequest)` returns the evidence a reviewer produces. In a comment,
// COMMIT_PLACEHOLDER becomes the PR head at the time the reviewer was asked.
const COMMIT_PLACEHOLDER = '{commit}';
function simulate({
  prNumber,
  behaviours,
  baseRepo = { stargazers_count: 10 },
  startMs = START,
  reviewers = SCENARIO_REVIEWERS,
  existing = [],
  manualReview,
  failingTriggers = [],
  acceptedFailingTriggers = [],
  pullCreatedAtMs = -60_000,
  headAt = () => SHA,
  draftAfterRequest = false,
  extraReviews = [],
  extraChecks = [],
  reviewComments = new Map(),
  workflowRequestedAt,
  failingReads = false,
  author = { login: 'author', type: 'User' },
  failingDeletes = false,
  failingLabelDeletes = false,
  failingMinimize = false,
}) {
  let clock = startMs;
  let pullCalls = 0;
  const requested = [];
  const reviewCommentReads = [];
  // Every write with the PR head at that moment, to prove a superseded run writes nothing.
  const writes = [];
  const record = (kind) => writes.push({ kind, head: headAt(clock, pullCalls) });
  const labels = new Set();
  const comments = [...existing];
  const deleted = [];
  const minimized = [];
  const logs = [];
  let nextId = 100;
  const evidenceNow = () => {
    const evidence = emptyEvidence();
    for (const request of requested) {
      const produced = behaviours[request.id]?.(clock - request.at);
      if (!produced) continue;
      const stamp = new Date(clock).toISOString();
      const [kind, value] = produced;
      const body = String(value).replaceAll(COMMIT_PLACEHOLDER, request.sha);
      if (kind === 'comment') evidence.issueComments.push(botComment(reviewer(request.id).botLogins[0], body, stamp));
      if (kind === 'review')
        evidence.reviews.push({
          user: { login: reviewer(request.id).botLogins[0] },
          state: 'COMMENTED',
          submitted_at: stamp,
          body,
        });
      if (kind === 'check')
        evidence.checkRuns.push({
          name: value.name,
          status: 'completed',
          conclusion: value.conclusion,
          completed_at: stamp,
        });
    }
    if (manualReview && clock >= START + manualReview.afterMs) {
      evidence.reviews.push({
        user: { login: manualReview.login },
        state: 'COMMENTED',
        submitted_at: new Date(manualReview.submittedAtMs ?? clock).toISOString(),
        body: 'Manual review summary',
      });
    }
    evidence.reviews.push(...extraReviews);
    evidence.issueComments.push(...comments);
    return evidence;
  };
  const stampTrigger = (reviewerId) => {
    if (failingTriggers.includes(reviewerId)) throw new Error('GitHub is unavailable');
    requested.push({ id: reviewerId, at: clock, sha: headAt(clock, pullCalls) });
  };
  const client = {
    getPull: async () => {
      pullCalls += 1;
      return {
        state: 'open',
        draft: draftAfterRequest && requested.length > 0,
        user: author,
        base: { repo: baseRepo },
        head: { sha: headAt(clock, pullCalls) },
        labels: [...labels].map((name) => ({ name })),
        created_at: isoAfter(pullCreatedAtMs),
      };
    },
    listIssueComments: async () => comments,
    listReviews: async () => {
      if (failingReads) {
        const error = new Error('GET /pulls/1/reviews failed with 502');
        error.status = 502;
        throw error;
      }
      return evidenceNow().reviews;
    },
    hasTopLevelReviewComment: async (_number, reviewId) => {
      reviewCommentReads.push(reviewId);
      const source = reviewComments.get(reviewId);
      const comments = typeof source === 'function' ? source() : source;
      return comments?.length ? comments.some((comment) => comment.in_reply_to_id == null) : undefined;
    },
    listCheckRuns: async () => [...extraChecks, ...evidenceNow().checkRuns],
    createComment: async (_number, body) => {
      record('createComment');
      nextId += 1;
      const comment = { id: nextId, node_id: `IC_${nextId}`, body, user: { login: 'github-actions[bot]' } };
      comments.push(comment);
      return comment;
    },
    minimizeComment: async (nodeId) => {
      record('minimizeComment');
      if (failingMinimize) throw new Error('GraphQL failed: Resource not accessible by integration');
      minimized.push(nodeId);
    },
    unminimizeComment: async (nodeId) => {
      record('unminimizeComment');
      const index = minimized.indexOf(nodeId);
      if (index !== -1) minimized.splice(index, 1);
    },
    updateComment: async (id, body) => {
      record('updateComment');
      comments.find((comment) => comment.id === id).body = body;
    },
    addLabel: async (_number, label) => {
      labels.add(label);
    },
    removeLabel: async (_number, label) => {
      record('removeLabel');
      if (failingLabelDeletes && labels.has(label)) throw new Error('Label removal unavailable');
      labels.delete(label);
    },
  };
  const triggerClient = {
    ...client,
    createComment: async (_number, body) => {
      record('trigger');
      const reviewerId = REVIEWERS.find((candidate) => candidate.trigger.body === body).id;
      if (acceptedFailingTriggers.includes(reviewerId)) {
        requested.push({ id: reviewerId, at: clock, sha: headAt(clock, pullCalls) });
        nextId += 1;
        comments.push({
          id: nextId,
          body,
          user: { login: 'trigger-user' },
          created_at: new Date(clock).toISOString(),
        });
        throw new Error('Socket hang up');
      }
      stampTrigger(reviewerId);
      nextId += 1;
      const comment = {
        id: nextId,
        body,
        user: { login: 'trigger-user' },
        created_at: new Date(clock).toISOString(),
      };
      comments.push(comment);
      return comment;
    },
    deleteComment: async (id) => {
      record('deleteComment');
      if (failingDeletes) {
        const error = new Error(`DELETE /issues/comments/${id} failed with 403`);
        error.status = 403;
        throw error;
      }
      comments.splice(
        comments.findIndex((comment) => comment.id === id),
        1,
      );
      deleted.push(id);
    },
    addLabel: async (_number, label) => {
      record('trigger');
      const reviewerId = REVIEWERS.find((candidate) => candidate.trigger.label === label).id;
      stampTrigger(reviewerId);
      labels.add(label);
      if (acceptedFailingTriggers.includes(reviewerId)) throw new Error('Socket hang up');
    },
  };
  // Merge reviewer-produced comments into what listIssueComments returns.
  client.listIssueComments = async () => evidenceNow().issueComments;
  const run = ({ headSha = SHA, ...options } = {}) =>
    runRotation({
      client,
      triggerClient,
      prNumber,
      headSha,
      workflowRequestedAt,
      ...options,
      reviewers,
      now: () => clock,
      sleep: async (milliseconds) => {
        clock += milliseconds;
      },
      log: (message) => logs.push(message),
    });
  return {
    run,
    requested,
    reviewCommentReads,
    labels,
    comments,
    writes,
    deleted,
    minimized,
    logs,
    advanceMinutes(minutes) {
      clock += minutes * 60_000;
    },
    minutes: () => (clock - START) / 60_000,
  };
}

const succeeds = (id) => (minutes) => {
  if (minutes < 3) return undefined;
  return id === 'qodo'
    ? [
        'comment',
        `<h3>Code Review by Qodo</h3>
${qodoCommitLink(COMMIT_PLACEHOLDER)}`,
      ]
    : ['review', id];
};
const rateLimited = (id) => () =>
  ({
    coderabbit: ['comment', 'Rate limit exceeded. Next review available in 12 minutes.'],
    qodo: ['comment', 'You have reached your usage limit.'],
    cubic: ['comment', 'cubic cannot start the review: review limit reached.'],
    sourcery: ['check', { name: 'Sourcery review', conclusion: 'skipped' }],
  })[id];
const silent = () => () => undefined;
// The notices CodeRabbit and cubic post when they refuse a bot-authored pull request, as seen on #1321.
const CODERABBIT_SEAT_REFUSAL = `<!-- This is an auto-generated comment: skip review by coderabbit.ai -->

> [!IMPORTANT]
> ## Review skipped
>
> This PR was authored by a bot without an assigned CodeRabbit review seat. Ask an organization administrator to assign a seat to the bot.`;
const CUBIC_BOT_REFUSAL =
  "@octocat Couldn't start the review: cubic doesn't review PRs from @mintlify[bot]. Turn on Review PRs for @mintlify[bot] in your Members settings.";
const MINTLIFY = { login: 'mintlify[bot]', type: 'Bot' };

test('a successful first reviewer ends the rotation after one request', async () => {
  const world = simulate({ prNumber: 1201, behaviours: { qodo: succeeds('qodo') } });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'qodo');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['qodo'],
  );
  assert.equal(world.labels.size, 0);
});

test('failures and a timeout fall through in order until one reviewer succeeds', async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: {
      qodo: rateLimited('qodo'),
      cubic: silent(),
      sourcery: rateLimited('sourcery'),
      coderabbit: succeeds('coderabbit'),
    },
  });
  const state = await world.run();
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['qodo', 'cubic', 'sourcery', 'coderabbit'],
  );
  assert.deepEqual(
    state.attempts.map((attempt) => attempt.outcome),
    ['failed', 'timeout', 'failed', 'success'],
  );
  assert.equal(state.reviewedBy, 'coderabbit');
  assert.ok(world.minutes() >= 15 && world.minutes() < 40, `took ${world.minutes()} minutes`);
});

function emptySourceryReview(id, overrides = {}) {
  return {
    id,
    user: { login: 'sourcery-ai[bot]' },
    state: 'COMMENTED',
    submitted_at: isoAfter(60_000),
    commit_id: SHA,
    body: '',
    ...overrides,
  };
}

test('a reply to an older inline thread does not finish the rotation and is looked up once', async () => {
  const world = simulate({
    prNumber: 1200,
    behaviours: { coderabbit: succeeds('coderabbit') },
    extraReviews: [
      emptySourceryReview(20, { commit_id: NEXT_SHA }),
      emptySourceryReview(21, { submitted_at: isoAfter(-120_000) }),
      emptySourceryReview(22),
    ],
    reviewComments: new Map([[22, [{ id: 100, in_reply_to_id: 99 }]]]),
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'coderabbit');
  assert.deepEqual(world.reviewCommentReads, [22]);
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['coderabbit'],
  );
});

test('an explicit review verdict can have an empty body', () => {
  for (const state of ['APPROVED', 'CHANGES_REQUESTED']) {
    const evidence = { ...emptyEvidence(), reviews: [emptySourceryReview(22, { state })] };
    assert.equal(evaluateReviewer(reviewer('sourcery'), evidence, START, SHA), 'success');
  }
});

test('an empty-body review with a new top-level inline comment finishes the rotation', async () => {
  const world = simulate({
    prNumber: 1200,
    behaviours: {},
    extraReviews: [emptySourceryReview(22)],
    reviewComments: new Map([[22, [{ id: 100, in_reply_to_id: 99 }, { id: 101 }]]]),
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'sourcery');
  assert.deepEqual(world.reviewCommentReads, [22]);
  assert.deepEqual(world.requested, []);
});

test('transient empty comment pages delay fallback until a submitted review becomes visible', async () => {
  const lookupMinutes = [];
  const world = simulate({
    prNumber: 1200,
    behaviours: {},
    extraReviews: [emptySourceryReview(22)],
    reviewComments: new Map([
      [
        22,
        () => {
          lookupMinutes.push(world.minutes());
          return lookupMinutes.length < 3 ? [] : [{ id: 101 }];
        },
      ],
    ]),
  });
  assert.equal((await world.run()).reviewedBy, 'sourcery');
  assert.deepEqual(world.reviewCommentReads, [22, 22, 22]);
  assert.deepEqual(
    lookupMinutes.map((minute) => minute - lookupMinutes[0]),
    [0, 1, 2],
  );
  assert.deepEqual(world.requested, []);

  let firstEmptyLookupMinutes;
  const empty = simulate({
    prNumber: 1200,
    behaviours: { coderabbit: succeeds('coderabbit') },
    extraReviews: [emptySourceryReview(22)],
    reviewComments: new Map([
      [
        22,
        () => {
          firstEmptyLookupMinutes ??= empty.minutes();
          return [];
        },
      ],
    ]),
  });
  assert.equal((await empty.run()).reviewedBy, 'coderabbit');
  const timeToFallback = (empty.requested[0].at - START) / 60_000 - firstEmptyLookupMinutes;
  assert.equal(timeToFallback, reviewer('sourcery').timeoutMinutes);
  assert.equal(empty.reviewCommentReads.length, timeToFallback + 1);
  assert.deepEqual(
    empty.requested.map((request) => request.id),
    ['coderabbit'],
  );
});

test('provider completion evidence still finishes after an inline reply', async () => {
  const world = simulate({
    prNumber: 1203,
    behaviours: { sourcery: () => ['check', { name: 'Sourcery review', conclusion: 'success' }] },
    extraReviews: [emptySourceryReview(22)],
    reviewComments: new Map([[22, [{ id: 100, in_reply_to_id: 99 }]]]),
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'sourcery');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['sourcery'],
  );
  assert.deepEqual(world.reviewCommentReads, [22]);
});

test('failure evidence is not delayed by an empty inline comment lookup', async () => {
  const existingState = {
    sha: SHA,
    startedAt: isoAfter(-60_000),
    status: 'running',
    attempts: [{ id: 'cubic', since: isoAfter(-60_000), triggered: true }],
  };
  const world = simulate({
    prNumber: 1203,
    behaviours: { sourcery: succeeds('sourcery') },
    existing: [
      { id: 1, user: { login: 'github-actions[bot]' }, body: renderState(existingState, SCENARIO_REVIEWERS) },
      botComment('cubic-dev-ai[bot]', 'You have reached your monthly review limit', isoAfter(0)),
    ],
    extraReviews: [
      {
        id: 22,
        user: { login: 'cubic-dev-ai[bot]' },
        commit_id: SHA,
        submitted_at: isoAfter(0),
        state: 'COMMENTED',
        body: '',
      },
    ],
    reviewComments: new Map([[22, []]]),
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'sourcery');
  assert.equal(state.attempts[0].outcome, 'failed');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['sourcery'],
  );
  assert.equal(world.requested[0].at, START);
  assert.deepEqual(world.reviewCommentReads, []);
});

test('(e) when every reviewer is quota-limited the commit is deferred, not failed and not reviewed', async () => {
  const world = simulate({
    prNumber: 1200,
    behaviours: {
      coderabbit: rateLimited('coderabbit'),
      qodo: rateLimited('qodo'),
      cubic: rateLimited('cubic'),
      sourcery: rateLimited('sourcery'),
    },
  });
  const state = await world.run();
  assert.equal(state.status, 'deferred');
  assert.equal(state.reviewedBy, undefined);
  assert.equal(exitCodeFor(state), 0);
  assert.equal(world.requested.length, 4);
  // A deferred status asks for a retry, so it is not collapsed.
  assert.deepEqual(world.minimized, []);
  const stateComments = world.comments.filter((comment) => comment.body.includes('ai-review-rotation'));
  assert.equal(stateComments.length, 1);
  const visible = stateComments[0].body;
  assert.match(visible, /deferred: no reviewer was available/);
  assert.match(visible, /CodeRabbit reported a limit or failure; Qodo reported a limit or failure/);
  assert.match(visible, /No review was completed\. To retry, re-run the original AI review rotation/);
  assert.doesNotMatch(visible, /reviewed by/);

  // The documented retry path: a re-run of the workflow asks the reviewers again for the same commit.
  const retried = await world.run({ retry: true });
  assert.equal(retried.status, 'deferred');
  assert.equal(world.requested.length, 8);
});

test('a manual review by another reviewer ends the rotation without asking a second one', async () => {
  const world = simulate({
    prNumber: 1200,
    behaviours: { coderabbit: silent() },
    manualReview: { login: 'cubic-dev-ai[bot]', afterMs: 5 * 60_000 },
  });
  const state = await world.run();
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['coderabbit'],
  );
  assert.equal(state.reviewedBy, 'cubic');
  assert.equal(state.attempts[0].outcome, 'superseded');
});

const singlePass = { singlePass: true, settleSeconds: 0 };
const resume = { ...singlePass, resumeOnly: true };

test('CodeRabbit requires at least ten confirmed stars on the base repository', async () => {
  for (const stars of [0, 7, 9, 10, 11, undefined, null, '10', 10.1]) {
    const world = simulate({
      prNumber: 1200,
      reviewers: REVIEWERS,
      behaviours: {},
      baseRepo: { stargazers_count: stars },
    });
    await world.run(singlePass);
    assert.deepEqual(ids(world.requested), [stars === 10 || stars === 11 ? 'coderabbit' : 'sourcery']);
  }
});

test('dropping below ten stars keeps an outstanding CodeRabbit review valid', async () => {
  const baseRepo = { stargazers_count: 10 };
  const world = simulate({
    prNumber: 1200,
    reviewers: REVIEWERS,
    behaviours: { coderabbit: succeeds('coderabbit') },
    baseRepo,
  });
  await world.run(singlePass);
  baseRepo.stargazers_count = 9;
  world.advanceMinutes(5);
  assert.equal((await world.run(resume)).reviewedBy, 'coderabbit');
  assert.deepEqual(ids(world.requested), ['coderabbit']);
});

test('Sourcery returns at the January UTC reset and quota notices advance without a timeout', async () => {
  const options = {
    prNumber: 1200,
    reviewers: REVIEWERS,
    baseRepo: {},
    behaviours: {
      sourcery: () => [
        'comment',
        "Sorry @author, Sourcery didn't review this pull request. You've used all 10,000 of your free open source reviewed lines for this month.",
      ],
      revix: () => [
        'comment',
        "<!-- revix:command-reply -->\n\nThis repository has used up today's free open-source reviews. They refill daily — ask again tomorrow.",
      ],
    },
  };
  const beforeReset = simulate({ ...options, startMs: START - 1 });
  await beforeReset.run(singlePass);
  assert.equal((await beforeReset.run(resume)).status, 'deferred');
  assert.deepEqual(ids(beforeReset.requested), ['revix']);

  const afterReset = simulate(options);
  await afterReset.run(singlePass);
  await afterReset.run(resume);
  const final = await afterReset.run(resume);
  assert.equal(final.status, 'deferred');
  assert.deepEqual(ids(afterReset.requested), ['sourcery', 'revix']);
  assert.deepEqual(
    final.attempts.map((attempt) => attempt.outcome),
    ['failed', 'failed'],
  );
  assert.equal(afterReset.minutes(), 0);
});

test('short jobs leave a pending request alone and record a later review only once', async () => {
  const world = simulate({ prNumber: 1200, reviewers: REVIEWERS, behaviours: { coderabbit: succeeds('coderabbit') } });
  assert.equal((await world.run(singlePass)).status, 'running');
  assert.equal(world.minutes(), 0);
  const writes = world.writes.length;
  assert.equal((await world.run(resume)).status, 'running');
  assert.equal(world.writes.length, writes);
  world.advanceMinutes(5);
  assert.equal((await world.run(resume)).reviewedBy, 'coderabbit');
  const finishedWrites = world.writes.length;
  assert.equal((await world.run({ ...resume, retry: true })).status, 'duplicate');
  assert.equal(world.writes.length, finishedWrites);
  assert.deepEqual(ids(world.requested), ['coderabbit']);
  assert.equal(world.labels.size, 0);
});

test('short jobs time out once at the original deadline and preserve reviewer order', async () => {
  const world = simulate({ prNumber: 1200, reviewers: REVIEWERS, behaviours: {} });
  await world.run(singlePass);
  world.advanceMinutes(reviewer('coderabbit').timeoutMinutes - 1);
  await world.run(resume);
  assert.deepEqual(ids(world.requested), ['coderabbit']);
  world.advanceMinutes(1);
  const fallback = await world.run(resume);
  assert.equal(fallback.attempts[0].outcome, 'timeout');
  await world.run(resume);
  assert.deepEqual(ids(world.requested), ['coderabbit', 'sourcery']);
});

test('scheduled checks do not start missing or superseded rotations', async () => {
  let head = SHA;
  const world = simulate({ prNumber: 1200, behaviours: {}, headAt: () => head });
  assert.equal((await world.run(resume)).status, 'inactive');
  assert.deepEqual(world.writes, []);
  await world.run(singlePass);
  const writes = world.writes.length;
  head = NEXT_SHA;
  assert.equal((await world.run({ ...resume, headSha: NEXT_SHA })).status, 'inactive');
  assert.equal(world.writes.length, writes);
  assert.deepEqual(ids(world.requested), ['coderabbit']);
});

test('a missed schedule checks late results but never restarts an expired rotation', async () => {
  for (const completed of [true, false]) {
    const world = simulate({
      prNumber: 1200,
      behaviours: completed ? { coderabbit: succeeds('coderabbit') } : {},
    });
    await world.run(singlePass);
    world.advanceMinutes(TOTAL_BUDGET_MINUTES + 5);
    const result = await world.run(resume);
    assert.equal(result.status, completed ? 'reviewed' : 'deferred');
    assert.equal((await world.run({ ...resume, retry: true })).status, 'duplicate');
    assert.deepEqual(ids(world.requested), ['coderabbit']);
  }
});

test('short jobs remember pending inline comments before the first trigger without extending the wait', async () => {
  const world = simulate({
    prNumber: 1200,
    behaviours: {},
    extraReviews: [emptySourceryReview(22, { submitted_at: isoAfter(0) })],
  });
  assert.equal((await world.run(singlePass)).status, 'running');
  const writes = world.writes.length;
  world.advanceMinutes(5);
  assert.equal((await world.run(resume)).status, 'running');
  assert.equal(world.writes.length, writes);
  assert.deepEqual(world.requested, []);
  world.advanceMinutes(reviewer('sourcery').timeoutMinutes - 5);
  await world.run(resume);
  assert.deepEqual(ids(world.requested), ['coderabbit']);
});

test('short jobs keep the initial workflow window for delayed exact-head reviews', async () => {
  const extraReviews = [];
  const world = simulate({ prNumber: 1200, reviewers: REVIEWERS, behaviours: {}, extraReviews });
  await world.run({ ...singlePass, workflowRequestedAt: isoAfter(-10 * 60_000) });
  world.advanceMinutes(5);
  extraReviews.push(emptySourceryReview(22, { submitted_at: isoAfter(-5 * 60_000), body: 'Review summary' }));
  assert.equal((await world.run(resume)).reviewedBy, 'sourcery');
  assert.deepEqual(ids(world.requested), ['coderabbit']);
});

test('a rerun resumes the recorded attempt instead of triggering again', async () => {
  const state = {
    sha: SHA,
    startedAt: isoAfter(0),
    status: 'running',
    attempts: [{ id: 'coderabbit', since: isoAfter(-60_000), triggered: true }],
  };
  const world = simulate({
    prNumber: 1200,
    behaviours: { coderabbit: succeeds('coderabbit') },
    existing: [{ id: 7, body: renderState(state), user: { login: 'github-actions[bot]' } }],
  });
  world.requested.push({ id: 'coderabbit', at: START - 60_000, sha: SHA });
  const result = await world.run();
  assert.equal(result.reviewedBy, 'coderabbit');
  assert.equal(world.requested.length, 1);
});

test('a finished rotation is not run again', async () => {
  const state = {
    sha: SHA,
    startedAt: isoAfter(0),
    status: 'reviewed',
    reviewedBy: 'qodo',
    attempts: [{ id: 'qodo', since: isoAfter(0), outcome: 'success' }],
  };
  const world = simulate({
    prNumber: 1200,
    behaviours: {},
    existing: [{ id: 7, body: renderState(state), user: { login: 'github-actions[bot]' } }],
  });
  const result = await world.run();
  assert.equal(result.status, 'duplicate');
  assert.equal(world.requested.length, 0);
  assert.deepEqual(world.writes, []);
});

test('a review by another reviewer releases the pending reviewer label', async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: silent() },
    manualReview: { login: 'cubic-dev-ai[bot]', afterMs: 5 * 60_000 },
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'cubic');
  assert.equal(state.attempts[0].id, 'qodo');
  assert.equal(world.labels.size, 0);
});

test('a review submitted before the rotation began does not end it', async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    pullCreatedAtMs: -60 * 60_000,
    manualReview: { login: 'cubic-dev-ai[bot]', afterMs: 0, submittedAtMs: START - 30 * 60_000 },
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'qodo');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['qodo'],
  );
});

test('a delayed rotation counts a completed exact-head review after the workflow request', async () => {
  const workflowRequestedAt = isoAfter(-30 * 60_000);
  const review = {
    user: { login: 'cubic-dev-ai[bot]' },
    commit_id: SHA,
    submitted_at: isoAfter(-10 * 60_000),
    state: 'COMMENTED',
    body: 'Manually requested review',
  };
  const world = simulate({ prNumber: 1201, behaviours: {}, workflowRequestedAt, extraReviews: [review] });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'cubic');
  assert.deepEqual(world.requested, []);

  const sameSecond = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    workflowRequestedAt,
    extraReviews: [{ ...review, submitted_at: workflowRequestedAt }],
  });
  assert.equal((await sameSecond.run()).reviewedBy, 'cubic');
  assert.deepEqual(sameSecond.requested, []);

  for (const otherReview of [
    { ...review, commit_id: NEXT_SHA },
    { ...review, commit_id: undefined },
    { ...review, submitted_at: isoAfter(-30 * 60_000 - 1000) },
    { ...review, submitted_at: isoAfter(-31 * 60_000) },
  ]) {
    const stale = simulate({
      prNumber: 1201,
      behaviours: { qodo: succeeds('qodo') },
      workflowRequestedAt,
      extraReviews: [otherReview],
    });
    assert.equal((await stale.run()).reviewedBy, 'qodo');
  }
});

test('an early Sourcery review must identify the app, PR and head within the workflow window', async () => {
  const prNumber = 1558;
  const check = {
    name: 'Sourcery review',
    app: { slug: 'sourcery-ai' },
    pull_requests: [{ number: prNumber }],
    head_sha: SHA,
    status: 'completed',
    conclusion: 'success',
    completed_at: isoAfter(-122_000),
  };
  const scenario = {
    prNumber,
    behaviours: { qodo: succeeds('qodo') },
    workflowRequestedAt: isoAfter(-120_000),
    pullCreatedAtMs: -125_000,
  };
  for (const conclusion of ['success', 'failure']) {
    const early = simulate({ ...scenario, extraChecks: [{ ...check, conclusion }] });
    assert.equal((await early.run()).reviewedBy, 'sourcery');
    assert.deepEqual(early.requested, []);
  }
  for (const change of [
    { head_sha: NEXT_SHA },
    { app: { slug: 'other' } },
    { pull_requests: [{ number: prNumber + 1 }] },
    { conclusion: 'skipped' },
    { completed_at: isoAfter(-126_000) },
  ]) {
    const ignored = simulate({ ...scenario, extraChecks: [{ ...check, ...change }] });
    assert.equal((await ignored.run()).reviewedBy, 'qodo');
  }
  const dismissed = simulate({
    ...scenario,
    extraChecks: [check],
    extraReviews: [{ user: { login: 'sourcery-ai[bot]' }, state: 'DISMISSED', commit_id: SHA }],
  });
  assert.equal((await dismissed.run()).reviewedBy, 'qodo');
  const old = simulate({
    ...scenario,
    pullCreatedAtMs: -200_000,
    extraChecks: [{ ...check, completed_at: isoAfter(-181_000) }],
  });
  assert.equal((await old.run()).reviewedBy, 'qodo');
});

test('dismissed reviews do not satisfy the qualifying review evidence requirement', async () => {
  const dismissed = {
    id: 42,
    user: { login: 'cubic-dev-ai[bot]' },
    commit_id: SHA,
    submitted_at: isoAfter(20_000),
    state: 'DISMISSED',
    body: 'Dismissed review',
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    extraReviews: [dismissed, { ...dismissed, id: 43, body: '' }],
    reviewComments: new Map([[43, [{ id: 101 }]]]),
  });
  assert.equal((await world.run()).reviewedBy, 'qodo');
  assert.deepEqual(world.reviewCommentReads, []);
});

test('an allowlisted bot pull request is reviewed without asking CodeRabbit', async () => {
  // PR 1200 would start with CodeRabbit for a human author.
  const world = simulate({
    prNumber: 1200,
    author: MINTLIFY,
    behaviours: {
      coderabbit: succeeds('coderabbit'),
      qodo: rateLimited('qodo'),
      cubic: () => ['comment', CUBIC_BOT_REFUSAL],
      sourcery: succeeds('sourcery'),
    },
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'sourcery');
  assert.deepEqual(
    state.attempts.map((attempt) => [attempt.id, attempt.outcome]),
    [
      ['qodo', 'failed'],
      ['cubic', 'failed'],
      ['sourcery', 'success'],
    ],
  );
  assert.ok(world.minutes() < 15, "a bot refusal must not wait out the reviewer's timeout");
});

test('Dependabot pull requests use the enabled bot-compatible reviewers', async () => {
  const world = simulate({
    prNumber: 1200,
    author: { login: 'dependabot[bot]', type: 'Bot' },
    reviewers: REVIEWERS,
    behaviours: { sourcery: succeeds('sourcery'), revix: succeeds('revix') },
  });
  const state = await world.run();
  assert.ok(['sourcery', 'revix'].includes(state.reviewedBy));
  assert.deepEqual(
    world.requested.map((request) => request.id),
    [state.reviewedBy],
  );
});

test('other bot pull requests get no rotation', async () => {
  const world = simulate({
    prNumber: 1200,
    author: { login: 'renovate[bot]', type: 'Bot' },
    behaviours: { coderabbit: succeeds('coderabbit') },
  });
  const state = await world.run();
  assert.equal(world.requested.length, 0);
  assert.equal(state.reviewedBy, undefined);
});

test("CodeRabbit's bot seat refusal moves on to the next reviewer at once", async () => {
  const world = simulate({
    prNumber: 1200,
    behaviours: { coderabbit: () => ['comment', CODERABBIT_SEAT_REFUSAL], qodo: succeeds('qodo') },
  });
  const state = await world.run();
  assert.deepEqual(
    state.attempts.map((attempt) => [attempt.id, attempt.outcome]),
    [
      ['coderabbit', 'failed'],
      ['qodo', 'success'],
    ],
  );
  assert.ok(world.minutes() < 15, 'a seat refusal must not wait out the timeout');
});

test('a trigger that fails is skipped and the next reviewer is asked', async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: { cubic: succeeds('cubic') },
    failingTriggers: ['qodo'],
  });
  const state = await world.run();
  assert.deepEqual(
    state.attempts.map((attempt) => [attempt.id, attempt.outcome]),
    [
      ['qodo', 'untriggered'],
      ['cubic', 'success'],
    ],
  );
  assert.equal(state.reviewedBy, 'cubic');
  assert.ok(world.minutes() < 15, 'a failed trigger must not wait out the timeout');
});

test('a lost label response and failed cleanup do not trigger a second reviewer', async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo'), cubic: succeeds('cubic') },
    acceptedFailingTriggers: ['qodo'],
    failingLabelDeletes: true,
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'qodo');
  assert.deepEqual(ids(world.requested), ['qodo']);
  assert.ok(world.logs.some((message) => message.includes('Label removal unavailable')));
});

test('a silent reviewer with a lost label response times out before fallback even if cleanup fails', async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: silent(), cubic: succeeds('cubic') },
    acceptedFailingTriggers: ['qodo'],
    failingLabelDeletes: true,
  });
  const state = await world.run();
  assert.equal(state.attempts[0].outcome, 'timeout');
  assert.equal(state.reviewedBy, 'cubic');
  const [first, second] = world.requested;
  assert.ok(second.at - first.at >= reviewer('qodo').timeoutMinutes * 60_000);
});

test('a rerun waits out an attempt a cancelled run may have sent, so no second reviewer is asked', async () => {
  const state = {
    sha: SHA,
    startedAt: isoAfter(0),
    status: 'running',
    attempts: [{ id: 'qodo', since: isoAfter(-60_000) }],
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo'), cubic: succeeds('cubic') },
    existing: [{ id: 7, body: renderState(state), user: { login: 'github-actions[bot]' } }],
  });
  // The cancelled run's trigger went out before it could record `triggered`.
  world.requested.push({ id: 'qodo', at: START - 60_000, sha: SHA });
  const result = await world.run();
  assert.equal(result.reviewedBy, 'qodo');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['qodo'],
  );
});

test('a resumed attempt that never went out times out before the next reviewer is asked', async () => {
  const state = {
    sha: SHA,
    startedAt: isoAfter(0),
    status: 'running',
    attempts: [{ id: 'qodo', since: isoAfter(-60_000) }],
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: { cubic: succeeds('cubic') },
    existing: [{ id: 7, body: renderState(state), user: { login: 'github-actions[bot]' } }],
  });
  const result = await world.run();
  assert.equal(result.attempts[0].outcome, 'timeout');
  assert.equal(result.reviewedBy, 'cubic');
  assert.equal(exitCodeFor(result), 0);
});

test('(a) the first push of a pull request gets a review keyed by its head commit', async () => {
  const world = simulate({ prNumber: 1201, behaviours: { qodo: succeeds('qodo') } });
  const state = await world.run();
  assert.equal(state.sha, SHA);
  assert.equal(state.status, 'reviewed');
  assert.equal(exitCodeFor(state), 0);
  assert.match(world.comments.at(-1).body, /AI review of commit aaaaaaa: reviewed by Qodo/);
});

test('(b) a dismissed prior review does not suppress a follow-up push without the ai-review label', async () => {
  const reviewed = {
    sha: SHA,
    startedAt: isoAfter(-30 * 60_000),
    status: 'reviewed',
    reviewedBy: 'coderabbit',
    attempts: [{ id: 'coderabbit', since: isoAfter(-30 * 60_000), outcome: 'success', triggered: true }],
  };
  const world = simulate({
    prNumber: 1200,
    behaviours: { coderabbit: succeeds('coderabbit') },
    headAt: () => NEXT_SHA,
    existing: [{ id: 7, body: renderState(reviewed), user: { login: 'github-actions[bot]' } }],
    extraReviews: [
      {
        user: { login: 'coderabbitai[bot]' },
        state: 'DISMISSED',
        submitted_at: isoAfter(-25 * 60_000),
        commit_id: SHA,
        body: 'Old dismissed review',
      },
    ],
  });
  const state = await world.run({ headSha: NEXT_SHA });
  assert.equal(state.status, 'reviewed');
  assert.equal(state.sha, NEXT_SHA);
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['coderabbit'],
  );
});

test('(b) a follow-up superseded during the settle wait requests no review', async () => {
  const reviewed = {
    sha: SHA,
    startedAt: isoAfter(-30 * 60_000),
    status: 'reviewed',
    reviewedBy: 'qodo',
    attempts: [{ id: 'qodo', since: isoAfter(-30 * 60_000), outcome: 'success', triggered: true }],
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    headAt: (clock) => (clock > START ? 'c'.repeat(40) : NEXT_SHA),
    existing: [{ id: 7, body: renderState(reviewed), user: { login: 'github-actions[bot]' } }],
  });
  const state = await world.run({ headSha: NEXT_SHA });
  assert.equal(state.status, 'superseded');
  assert.deepEqual(world.requested, []);
  assert.deepEqual(world.writes, []);
});

test('(b) a push after a completed review automatically gets a new review without a label', async () => {
  const reviewed = {
    sha: SHA,
    startedAt: isoAfter(-30 * 60_000),
    status: 'reviewed',
    reviewedBy: 'qodo',
    attempts: [{ id: 'qodo', since: isoAfter(-30 * 60_000), outcome: 'success', triggered: true }],
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    headAt: () => NEXT_SHA,
    existing: [{ id: 7, body: renderState(reviewed), user: { login: 'github-actions[bot]' } }],
    // A late review of the earlier commit must not count for the new one.
    extraReviews: [
      {
        user: { login: 'cubic-dev-ai[bot]' },
        state: 'COMMENTED',
        submitted_at: isoAfter(0),
        commit_id: SHA,
        body: 'Earlier review summary',
      },
    ],
  });
  const state = await world.run({ headSha: NEXT_SHA });
  assert.equal(state.sha, NEXT_SHA);
  assert.equal(state.reviewedBy, 'qodo');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['qodo'],
  );
  assert.equal(world.comments.length, 1, 'the state comment is reused, not duplicated');
  assert.match(world.comments[0].body, /commit bbbbbbb: reviewed by Qodo/);
});

test("(b) Qodo's late review of the earlier commit does not count for the new one", async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    headAt: () => NEXT_SHA,
    existing: [
      botComment(
        'qodo-code-review[bot]',
        `<h3>Code Review by Qodo</h3>
${qodoCommitLink(SHA)}`,
        isoAfter(30_000),
      ),
    ],
  });
  const state = await world.run({ headSha: NEXT_SHA });
  assert.equal(state.reviewedBy, 'qodo');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['qodo'],
    'Qodo is asked for the new commit instead of being credited with the old review',
  );
});

test('(c) duplicate events for one commit produce one review', async () => {
  const world = simulate({ prNumber: 1201, behaviours: { qodo: succeeds('qodo') } });
  const first = await world.run();
  const writesAfterFirst = world.writes.length;
  const second = await world.run();
  const reopened = await world.run();
  assert.equal(first.status, 'reviewed');
  assert.equal(second.status, 'duplicate');
  assert.equal(reopened.status, 'duplicate');
  assert.equal(world.requested.length, 1);
  assert.equal(world.writes.length, writesAfterFirst);
  // A re-run never repeats a completed review.
  assert.equal((await world.run({ retry: true })).status, 'duplicate');
});

test('(d) a run whose commit was superseded by a newer push posts nothing more', async () => {
  const pushedAt = START + 5 * 60_000;
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: silent() },
    headAt: (clock) => (clock < pushedAt ? SHA : NEXT_SHA),
  });
  const state = await world.run();
  assert.equal(state.status, 'superseded');
  assert.equal(exitCodeFor(state), 0);
  assert.deepEqual(
    world.writes.filter((write) => write.head !== SHA),
    [],
  );
  assert.match(world.comments[0].body, /waiting for Qodo/);
  assert.ok(world.labels.has('ai-review:qodo'), 'the label now belongs to the newer run');
});

test('(d) the head is re-checked right before each write, not only when polling', async () => {
  // The head moves between the poll that started the pass and the first write (after the start and settle reads).
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    headAt: (_clock, pullCalls) => (pullCalls <= 3 ? SHA : NEXT_SHA),
  });
  const state = await world.run();
  assert.equal(state.status, 'superseded');
  assert.deepEqual(world.writes, []);
  assert.equal(world.requested.length, 0);
});

test('(f) a GitHub API error fails the run instead of reporting a deferral', async () => {
  const world = simulate({ prNumber: 1201, behaviours: {}, failingReads: true });
  await assert.rejects(world.run(), /failed with 502/);
  assert.equal(exitCodeFor({ status: 'exhausted' }), 1);
});

test('a reviewer that could not be asked at all is a workflow fault', async () => {
  const world = simulate({
    prNumber: 1200,
    behaviours: { qodo: rateLimited('qodo'), cubic: rateLimited('cubic'), sourcery: rateLimited('sourcery') },
    failingTriggers: ['coderabbit'],
  });
  const state = await world.run();
  assert.equal(state.status, 'exhausted');
  assert.equal(exitCodeFor(state), 1);
  assert.match(world.comments.at(-1).body, /failed: a reviewer could not be asked \(CodeRabbit could not be asked/);
});

test('no enabled reviewer is a configuration fault', async () => {
  await assert.rejects(
    runRotation({ client: {}, prNumber: 1200, headSha: SHA, reviewers: [] }),
    /No AI reviewer is enabled/,
  );
});

test('a second push during the settle delay costs no reviewer request', async () => {
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    headAt: (clock) => (clock < START + 30_000 ? SHA : NEXT_SHA),
  });
  const state = await world.run();
  assert.equal(state.status, 'superseded');
  assert.equal(exitCodeFor(state), 0);
  assert.deepEqual(world.writes, []);
  assert.equal(world.requested.length, 0);
});

test('reviewers that failed or timed out on the previous commit are asked last', async () => {
  const previous = {
    sha: SHA,
    startedAt: isoAfter(-60 * 60_000),
    status: 'reviewed',
    reviewedBy: 'sourcery',
    attempts: [
      { id: 'qodo', since: isoAfter(-60 * 60_000), triggered: true, outcome: 'failed' },
      { id: 'cubic', since: isoAfter(-55 * 60_000), triggered: true, outcome: 'timeout' },
      { id: 'sourcery', since: isoAfter(-40 * 60_000), triggered: true, outcome: 'success' },
    ],
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: { sourcery: rateLimited('sourcery'), coderabbit: rateLimited('coderabbit'), qodo: succeeds('qodo') },
    headAt: () => NEXT_SHA,
    existing: [{ id: 7, body: renderState(previous), user: { login: 'github-actions[bot]' } }],
  });
  const state = await world.run({ headSha: NEXT_SHA });
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['sourcery', 'coderabbit', 'qodo'],
  );
  assert.equal(state.reviewedBy, 'qodo');
  assert.deepEqual(nextReviewer(1201, [], SCENARIO_REVIEWERS, ['qodo', 'cubic', 'sourcery', 'coderabbit']).id, 'qodo');
});

test('a running rotation older than the time budget starts again instead of being deferred', async () => {
  const stale = {
    sha: SHA,
    startedAt: isoAfter(-120 * 60_000),
    status: 'running',
    attempts: [{ id: 'qodo', since: isoAfter(-120 * 60_000), triggered: true }],
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: { qodo: succeeds('qodo') },
    existing: [{ id: 7, body: renderState(stale), user: { login: 'github-actions[bot]' } }],
  });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'qodo');
  assert.equal(Date.parse(state.startedAt) >= START, true);
});

test('a restarted stale rotation still counts a review completed since the old start', async () => {
  const stale = {
    sha: SHA,
    startedAt: isoAfter(-120 * 60_000),
    status: 'running',
    attempts: [{ id: 'qodo', since: isoAfter(-120 * 60_000), triggered: true }],
  };
  const world = simulate({
    prNumber: 1201,
    behaviours: {},
    existing: [
      { id: 7, body: renderState(stale), user: { login: 'github-actions[bot]' } },
      botComment(
        'qodo-code-review[bot]',
        `<h3>Code Review by Qodo</h3>
${qodoCommitLink(SHA)}`,
        isoAfter(-110 * 60_000),
      ),
    ],
  });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'qodo');
  assert.deepEqual(world.requested, []);
});

// PR 1202 asks cubic, the reviewer triggered by a comment, first.
const triggerComments = (world) => world.comments.filter((comment) => comment.user.login === 'trigger-user');

test('a successful Revix check ends the rotation and removes the trigger without a submitted review', async () => {
  const world = simulate({
    prNumber: 1202,
    reviewers: REVIEWERS,
    behaviours: {
      revix: () => ['check', { name: 'Revix Review', conclusion: 'success' }],
    },
  });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'revix');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['revix'],
  );
  assert.deepEqual(triggerComments(world), []);
  assert.equal(world.deleted.length, 1);
});

test('Revix cooldown falls through to the next enabled reviewer and cleans up its request', async () => {
  const world = simulate({
    prNumber: 1202,
    reviewers: REVIEWERS,
    behaviours: {
      revix: () => ['review', '![](https://api.revix.ai/badges/free-quota-reached.svg)'],
      coderabbit: succeeds('coderabbit'),
    },
  });
  const state = await world.run();
  assert.deepEqual(
    state.attempts.map(({ id, outcome }) => [id, outcome]),
    [
      ['revix', 'failed'],
      ['coderabbit', 'success'],
    ],
  );
  assert.deepEqual(triggerComments(world), []);
});

test('a late review from a previously requested disabled reviewer completes the rotation', async () => {
  const world = simulate({
    prNumber: 1200,
    reviewers: REVIEWERS,
    behaviours: {
      coderabbit: silent(),
    },
    existing: [
      {
        id: 50,
        node_id: 'IC_50',
        user: { login: 'github-actions[bot]' },
        body: renderState({
          sha: SHA,
          startedAt: new Date(START).toISOString(),
          status: 'running',
          attempts: [{ id: 'cubic', since: new Date(START).toISOString(), outcome: 'timeout' }],
          askLast: [],
        }),
      },
    ],
    manualReview: { login: 'cubic-dev-ai[bot]', afterMs: 120_000 },
  });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'cubic');
  assert.equal(world.requested.includes('sourcery'), false);
});

test('an untriggered disabled reviewer attempt does not allow its unrequested review to end the rotation', async () => {
  const world = simulate({
    prNumber: 1200,
    reviewers: REVIEWERS,
    behaviours: {
      coderabbit: succeeds('coderabbit'),
    },
    existing: [
      {
        id: 50,
        node_id: 'IC_50',
        user: { login: 'github-actions[bot]' },
        body: renderState({
          sha: SHA,
          startedAt: new Date(START).toISOString(),
          status: 'running',
          attempts: [{ id: 'cubic', since: new Date(START).toISOString(), outcome: 'untriggered' }],
          askLast: [],
        }),
      },
    ],
    manualReview: { login: 'cubic-dev-ai[bot]', afterMs: 60_000 },
  });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'coderabbit');
});

test('an accepted comment trigger whose response is lost reconciles without asking a second reviewer', async () => {
  const world = simulate({
    prNumber: 1202,
    reviewers: REVIEWERS,
    acceptedFailingTriggers: ['revix'],
    behaviours: {
      revix: succeeds('revix'),
      coderabbit: succeeds('coderabbit'),
    },
  });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'revix');
  assert.deepEqual(
    world.requested.map((request) => request.id),
    ['revix'],
  );
  assert.equal(world.deleted.length, 1);
  assert.deepEqual(triggerComments(world), []);
});

test('a resumed comment attempt without a saved triggerCommentId still deletes its request comment', async () => {
  const world = simulate({
    prNumber: 1202,
    reviewers: REVIEWERS,
    behaviours: {},
    existing: [
      {
        id: 7,
        node_id: 'IC_7',
        body: renderState({
          sha: SHA,
          startedAt: isoAfter(-5 * 60_000),
          status: 'running',
          attempts: [{ id: 'revix', since: isoAfter(-5 * 60_000) }],
        }),
        user: { login: 'github-actions[bot]' },
      },
      {
        id: 55,
        body: '@revix-ai-review review',
        user: { login: 'trigger-user' },
        created_at: isoAfter(-4 * 60_000),
      },
    ],
    manualReview: { login: 'revix-ai-review[bot]', afterMs: 60_000 },
  });
  const state = await world.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(state.reviewedBy, 'revix');
  assert.ok(world.deleted.includes(55));
  assert.deepEqual(triggerComments(world), []);
});

test('the pending request comment is removed when a PR becomes a draft during review', async () => {
  const world = simulate({ prNumber: 1202, behaviours: {}, draftAfterRequest: true });
  await world.run();
  assert.equal(world.deleted.length, 1);
  assert.deepEqual(triggerComments(world), []);
  assert.equal(parseState(world.comments[0].body).attempts[0].triggerCommentId, undefined);
});

test("cubic's request comment is deleted once its review is in", async () => {
  const world = simulate({ prNumber: 1202, behaviours: { cubic: succeeds('cubic') } });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'cubic');
  assert.equal(world.deleted.length, 1);
  assert.deepEqual(triggerComments(world), []);
  assert.equal(state.attempts[0].triggerCommentId, undefined);
  assert.equal(parseState(world.comments[0].body).attempts[0].triggerCommentId, undefined);
});

test("cubic's request comment is deleted when it fails or times out and the next reviewer is asked", async () => {
  for (const cubic of [rateLimited('cubic'), silent()]) {
    const world = simulate({ prNumber: 1202, behaviours: { cubic, sourcery: succeeds('sourcery') } });
    const state = await world.run();
    assert.deepEqual(
      state.attempts.map((attempt) => attempt.id),
      ['cubic', 'sourcery'],
    );
    assert.equal(state.reviewedBy, 'sourcery');
    assert.equal(world.deleted.length, 1);
    assert.deepEqual(triggerComments(world), []);
  }
});

test('a request comment that cannot be deleted is logged and the rotation carries on', async () => {
  const world = simulate({
    prNumber: 1202,
    behaviours: { cubic: rateLimited('cubic'), sourcery: succeeds('sourcery') },
    failingDeletes: true,
  });
  const state = await world.run();
  assert.equal(state.reviewedBy, 'sourcery');
  assert.equal(exitCodeFor(state), 0);
  assert.equal(triggerComments(world).length, 1);
  assert.ok(world.logs.some((message) => /Deleting the request comment for cubic failed: .*403/.test(message)));
});

test('a request comment left by a superseded run is deleted by the next commit', async () => {
  const running = {
    sha: SHA,
    startedAt: isoAfter(-5 * 60_000),
    status: 'running',
    attempts: [{ id: 'cubic', since: isoAfter(-5 * 60_000), triggered: true, triggerCommentId: 55 }],
  };
  const world = simulate({
    prNumber: 1202,
    behaviours: { cubic: succeeds('cubic') },
    headAt: () => NEXT_SHA,
    existing: [
      { id: 7, node_id: 'IC_7', body: renderState(running), user: { login: 'github-actions[bot]' } },
      { id: 55, body: '@cubic-dev-ai review this PR', user: { login: 'trigger-user' } },
    ],
  });
  const state = await world.run({ headSha: NEXT_SHA });
  assert.equal(state.reviewedBy, 'cubic');
  assert.ok(world.deleted.includes(55));
  assert.deepEqual(triggerComments(world), []);
});

test('the finished status comment is collapsed, best effort', async () => {
  const world = simulate({ prNumber: 1201, behaviours: { qodo: succeeds('qodo') } });
  await world.run();
  assert.deepEqual(world.minimized, [world.comments[0].node_id]);

  const failing = simulate({ prNumber: 1201, behaviours: { qodo: succeeds('qodo') }, failingMinimize: true });
  const state = await failing.run();
  assert.equal(state.status, 'reviewed');
  assert.equal(exitCodeFor(state), 0);
  assert.ok(failing.logs.some((message) => /Collapsing the status comment failed/.test(message)));
  // The hidden state stays readable for the merge gate and the next rotation.
  assert.equal(parseState(failing.comments[0].body).reviewedBy, 'qodo');
});

test('a running state with no attempt yet still renders', () => {
  assert.match(statusLine({ sha: SHA, status: 'running', attempts: [] }), /commit aaaaaaa: starting\./);
});

test('short jobs share the original budget and preserve the reviewer windows', () => {
  const definition = parse(workflow);
  const job = definition.jobs.rotate;
  assert.equal(job['timeout-minutes'], 8);
  assert.equal(job['runs-on'], 'ubuntu-slim');
  assert.equal(job.strategy['fail-fast'], false);
  assert.equal(job.strategy['max-parallel'], 4);
  assert.equal(job.strategy.matrix.include, '${{ fromJSON(needs.current-head.outputs.targets) }}');
  assert.deepEqual(definition.on.schedule, [{ cron: '2-59/5 * * * *' }]);
  assert.equal(TOTAL_BUDGET_MINUTES, 65);
  for (const reviewer of enabledReviewers()) assert.equal(reviewer.timeoutMinutes, 15);
  const reviewMinutes = enabledReviewers().reduce((minutes, reviewer) => minutes + reviewer.timeoutMinutes, 0);
  const pendingDisabledMinutes = Math.max(
    0,
    ...REVIEWERS.filter((reviewer) => !reviewer.enabled).map((reviewer) => reviewer.timeoutMinutes),
  );
  assert.ok(TOTAL_BUDGET_MINUTES >= reviewMinutes + pendingDisabledMinutes);
});

test('the current-head preflight distinguishes a closed PR from a failed GitHub lookup', () => {
  const step = parse(workflow).jobs['current-head'].steps.find(({ id }) => id === 'head');
  const script = step.run.match(/node -e '([^']+)'/)[1];
  function lookup(status) {
    const mock = `globalThis.fetch = async () => new Response('{"state":"closed"}', {status: ${status}});`;
    return spawnSync(process.execPath, ['-e', mock + script], { encoding: 'utf8', windowsHide: true });
  }
  const closed = lookup(200);
  assert.equal(closed.status, 0, closed.stderr);
  assert.equal(closed.stdout, '');
  const error = lookup(503);
  assert.equal(error.status, 1);
  assert.match(error.stderr, /HTTP 503/);
});

test('only the rotation step receives the separate reviewer trigger credential', () => {
  const definition = parse(workflow);
  const rotate = definition.jobs.rotate.steps.find((step) =>
    /^\s*node\s+\.github\/scripts\/ai-review-rotation\.mjs\s*$/.test(step.run ?? ''),
  );
  assert.ok(rotate, 'Expected a step running the AI review rotation');
  assert.equal(rotate.env.GITHUB_TOKEN, '${{ github.token }}');
  assert.equal(rotate.env.AI_REVIEW_TRIGGER_TOKEN, '${{ secrets.AI_REVIEW_TRIGGER_TOKEN }}');

  // Count direct references across all fields, including inputs and inline commands.
  const references = JSON.stringify(definition).match(/secrets\s*(?:\.\s*|\[\s*')AI_REVIEW_TRIGGER_TOKEN\b/gi);
  assert.equal(references?.length, 1);
});

test('the workflow keeps the security-sensitive shape', () => {
  assert.match(workflow, /workflow_run:\s*\n\s*workflows: \[check\]\s*\n\s*types: \[requested\]/);
  assert.doesNotMatch(workflow, /pull_request_target/);
  assert.doesNotMatch(workflow, /synchronize/);
  assert.match(workflow, /workflow_run\.head_repository\.full_name == github\.repository/);
  assert.match(workflow, /ref: \$\{\{ github\.event\.repository\.default_branch \}\}/);
  assert.doesNotMatch(workflow, /ref:.*pull_request\.head/);
  assert.equal(parse(workflow).jobs.rotate.concurrency.group, 'ai-review-rotation-${{ matrix.number }}');
  assert.match(workflow, /concurrency:\s*\n\s*group: ai-review-rotation-[^\n]+\n\s*queue: max/);
  assert.doesNotMatch(workflow, /cancel-in-progress: true/);
  const job = parse(workflow).jobs.rotate;
  assert.equal(job.needs, 'current-head');
  assert.equal(job.if, "needs.current-head.outputs.targets != '' && needs.current-head.outputs.targets != '[]'");
  assert.ok(workflow.indexOf('concurrency:') > workflow.indexOf('rotate:'));
  const env = job.steps.at(-1).env;
  assert.equal(env.REVIEW_HEAD_SHA, '${{ matrix.sha }}');
  assert.equal(env.REVIEW_PR_NUMBER, '${{ matrix.number }}');
  assert.equal(env.REVIEW_RESUME_ONLY, "${{ github.event_name == 'schedule' }}");
  assert.match(workflow, /actions\/checkout@[0-9a-f]{40} # v/);
  assert.match(workflow, /workflow_run\.event == 'pull_request'/);
});

test('createClient rejects invalid repository slugs and path-traversal segments', async () => {
  for (const badRepo of ['', 'no-slash', '../other', 'owner/..', 'owner/repo/extra', 'https://evil.test/a/b']) {
    assert.throws(() => createClient({ token: 't', repository: badRepo }), /Invalid GitHub repository slug/);
  }
  const client = createClient({
    token: 't',
    repository: 'loadwise-dev/loadwise',
    fetchImplementation: async () => new Response('{}', { status: 200 }),
  });
  assert.throws(() => client.getPull('../other'), /Invalid GitHub API pull number/);
  assert.throws(() => client.listCheckRuns('abc/def'), /Invalid GitHub API commit sha/);
  await assert.rejects(() => client.removeLabel(1, '..'), /Invalid GitHub API label/);
});
