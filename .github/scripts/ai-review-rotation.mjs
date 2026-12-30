// Review each new head of a ready pull request. The first reviewer rotates with the PR number.
// Reviewers that failed on the previous commit go last. Ask the next reviewer only after a failure,
// quota limit or timeout. See CONTRIBUTING.md, "Automatic AI review".
//
// To add a reviewer, append an entry to REVIEWERS. To switch one off, set `enabled: false`.
import fs from 'node:fs';
import { pathToFileURL } from 'node:url';
import { createClient } from './ai-review-client.mjs';

export { createClient };

export const MARKER_PREFIX = '<!-- ai-review-rotation:v1 ';
const MARKER_SUFFIX = ' -->';
const DEFAULT_TIMEOUT_MINUTES = 15;
const CODERABBIT_MIN_STARS = 10;
const SOURCERY_RESUME_AT = Date.parse('2027-01-01T00:00:00Z');
// All jobs resuming a rotation share this wall-clock budget.
export const TOTAL_BUDGET_MINUTES = 65;
// Each poll makes four or more REST calls; a slower poll keeps several waiting PRs inside GITHUB_TOKEN's hourly limit.
const POLL_INTERVAL_SECONDS = 60;
// Wait before the first request so a quick follow-up push supersedes this run before it spends a reviewer's quota.
const SETTLE_SECONDS = 75;
// Outcomes of the previous commit's rotation that suggest a reviewer is out of quota or unavailable for now.
const CARRIED_OUTCOMES = new Set(['failed', 'timeout']);
// A reviewer's own notices sit at the top of its comment; later text can quote reviewed code.
const NOTICE_HEAD_LENGTH = 800;
// Absorbs clock differences between the runner and GitHub.
const CLOCK_SLACK_MS = 60_000;
const GITHUB_ACTIONS_LOGIN = 'github-actions[bot]';
// Bot authors whose pull requests still get the rotation: Mintlify's docs edits are prose no other check reviews.
export const REVIEWED_BOT_AUTHORS = ['mintlify[bot]', 'dependabot[bot]'];
const SHORT_SHA_LENGTH = 7;
const RETRY_HINT =
  "To retry, re-run the original AI review rotation for this commit from the Actions tab, or comment a reviewer's command (see CONTRIBUTING.md).";
const OUTCOME_REASONS = {
  failed: 'reported a limit or failure',
  timeout: 'posted nothing in time',
  untriggered: 'could not be asked',
  superseded: 'overtaken by another review',
};

/**
 * Fields: `trigger` is a label (the reviewer's own auto review is gated on it) or a comment.
 * `reviewCountsAsSuccess`: a submitted PR review by one of `botLogins` counts when it has a summary, an
 * explicit verdict, or a new top-level inline comment.
 * `failureReview`: matches a submitted review that reports a refusal.
 * `successComment` / `failureComment`: matched against bot issue comments (failure only against the first 800
 * characters). A success comment counts only when it links the reviewed commit (`commit/<sha>`), because a comment
 * carries no commit of its own and a review of an earlier push can land during this one's rotation. `checkRun`: a check run whose name matches; a conclusion in `failure` means the review did not happen.
 * `reviewsBotAuthors: false`: never asked on a bot-authored pull request.
 */
export const REVIEWERS = [
  {
    id: 'coderabbit',
    name: 'CodeRabbit',
    enabled: true,
    trigger: { kind: 'label', label: 'ai-review:coderabbit' },
    timeoutMinutes: DEFAULT_TIMEOUT_MINUTES,
    botLogins: ['coderabbitai[bot]'],
    reviewCountsAsSuccess: true,
    // Our plan has no review seat for bots, so CodeRabbit refuses bot-authored pull requests; the seat notice below
    // still counts as a failure should it be asked anyway.
    reviewsBotAuthors: false,
    failureComment:
      /rate limit exceeded|review limit reached|next (included )?review available|without an assigned CodeRabbit review seat/i,
    checkRun: {
      name: /^CodeRabbit$/,
      success: ['success'],
      failure: ['failure', 'cancelled', 'timed_out', 'action_required'],
    },
  },
  {
    id: 'qodo',
    name: 'Qodo',
    // Qodo's free open-source plan reviews only repositories with 200 or more stars, and the paid app paused its
    // reviews. Set to true once the repository qualifies.
    enabled: false,
    trigger: { kind: 'label', label: 'ai-review:qodo' },
    timeoutMinutes: DEFAULT_TIMEOUT_MINUTES,
    // The free open-source app reviews now; the older login stays so comments it left on earlier PRs still count.
    botLogins: ['qodo-free-for-open-source-projects[bot]', 'qodo-code-review[bot]'],
    reviewCountsAsSuccess: false,
    successComment: /Code Review by Qodo/,
    failureComment:
      /(usage|rate|quota|credit)s?\W.{0,40}limit|limit.{0,40}(reached|exceeded)|out of (credits|quota)|failed to (generate|run|complete)|reviews are paused/i,
  },
  {
    id: 'cubic',
    name: 'cubic',
    // Retain the reviewer metadata for rotations that already recorded a cubic request.
    enabled: false,
    trigger: { kind: 'comment', body: '@cubic-dev-ai review this PR' },
    timeoutMinutes: DEFAULT_TIMEOUT_MINUTES,
    botLogins: ['cubic-dev-ai[bot]'],
    reviewCountsAsSuccess: true,
    failureComment:
      /(reached|exceeded).{0,60}(review|trial|monthly).{0,20}limit|trial.{0,40}limit|(can|couldn)'?t start the review|cannot (start|run) the review/i,
    checkRun: { name: /cubic/i, success: ['success'], failure: ['failure', 'cancelled', 'timed_out'] },
  },
  {
    id: 'sourcery',
    name: 'Sourcery',
    enabled: true,
    trigger: { kind: 'label', label: 'sourcery-review' },
    timeoutMinutes: DEFAULT_TIMEOUT_MINUTES,
    botLogins: ['sourcery-ai[bot]'],
    reviewCountsAsSuccess: true,
    failureComment: /used all [\d,]+ of your free open source reviewed lines for this month/i,
    // Sourcery's "Sourcery review" check is skipped when a rate limit or the re-review cap applies, and fails only
    // when it found blocking issues, which still means it reviewed.
    checkRun: {
      name: /^Sourcery review$/,
      success: ['success', 'failure'],
      failure: ['skipped', 'cancelled', 'timed_out'],
    },
  },
  {
    id: 'revix',
    name: 'Revix',
    enabled: true,
    trigger: { kind: 'comment', body: '@revix-ai-review review' },
    timeoutMinutes: DEFAULT_TIMEOUT_MINUTES,
    botLogins: ['revix-ai-review[bot]'],
    reviewCountsAsSuccess: true,
    failureComment: /this repository has used up today's free open-source reviews/i,
    // Revix can submit a summary with a quota notice in place of a full review.
    failureReview: /\/badges\/free-quota-reached\.svg|free open-source reviews are in cooldown/i,
    // Both findings and skipped reviews can produce a neutral check.
    checkRun: { name: /^Revix Review$/, success: ['success'], failure: ['failure', 'cancelled', 'timed_out'] },
  },
  {
    id: 'greptile',
    name: 'Greptile',
    // Greptile reviews only repositories with 50 or more stars. Set to true after enrolling.
    enabled: false,
    trigger: { kind: 'comment', body: '@greptileai' },
    timeoutMinutes: DEFAULT_TIMEOUT_MINUTES,
    botLogins: ['greptile-apps[bot]'],
    reviewCountsAsSuccess: true,
    failureComment: /(reached|exceeded).{0,60}(review|plan|monthly).{0,20}limit|review failed/i,
    checkRun: { name: /greptile/i, success: ['success', 'failure'], failure: ['cancelled', 'timed_out'] },
  },
];

export function enabledReviewers(reviewers = REVIEWERS) {
  return reviewers.filter((reviewer) => reviewer.enabled);
}

// Apply availability only to new requests, so a response to an earlier request still counts.
function canRequestReviewer(reviewer, pull, timestamp) {
  if (reviewer.reviewsBotAuthors === false && isBotAuthored(pull)) return false;
  if (reviewer.id === 'coderabbit') {
    const stars = pull.base?.repo?.stargazers_count;
    return Number.isSafeInteger(stars) && stars >= CODERABBIT_MIN_STARS;
  }
  return reviewer.id !== 'sourcery' || timestamp >= SOURCERY_RESUME_AT;
}

/** Enabled reviewers in the order to ask them: the list rotated so PR number mod N comes first. */
export function rotationOrder(prNumber, reviewers = REVIEWERS) {
  const enabled = enabledReviewers(reviewers);
  if (enabled.length === 0) return [];
  const start = prNumber % enabled.length;
  return [...enabled.slice(start), ...enabled.slice(0, start)];
}

/**
 * The first reviewer in rotation order that has not been asked yet, or undefined once all were. Reviewers in
 * `askLast` keep their rotation order but come after every other one.
 */
export function nextReviewer(prNumber, attempts, reviewers = REVIEWERS, askLast = []) {
  const asked = new Set(attempts.map((attempt) => attempt.id));
  const unasked = rotationOrder(prNumber, reviewers).filter((reviewer) => !asked.has(reviewer.id));
  return unasked.find((reviewer) => !askLast.includes(reviewer.id)) ?? unasked[0];
}

/** Reviewers that failed or timed out in a stored rotation, to be asked last in the next one. */
export function carriedAskLast(stored) {
  const ids = (stored?.attempts ?? [])
    .filter((attempt) => CARRIED_OUTCOMES.has(attempt.outcome))
    .map((attempt) => attempt.id);
  return [...new Set(ids)];
}

export function isBotAuthored(pull) {
  const author = pull.user ?? {};
  return author.type === 'Bot' || String(author.login).endsWith('[bot]');
}

/** Drafts and bot-authored pull requests get no automatic review, except from REVIEWED_BOT_AUTHORS. */
export function isEligible(pull) {
  if (pull.draft || pull.state !== 'open') return false;
  return !isBotAuthored(pull) || REVIEWED_BOT_AUTHORS.includes(pull.user.login);
}

function laterThan(timestamp, sinceMs) {
  return Boolean(timestamp) && Date.parse(timestamp) >= sinceMs;
}

function findTriggerComment(comments, reviewer, sinceMs) {
  if (reviewer?.trigger.kind !== 'comment') return undefined;
  return comments
    .filter((comment) => comment.body === reviewer.trigger.body && laterThan(comment.created_at, sinceMs))
    .at(-1);
}

function reviewsSince(reviewer, evidence, sinceMs, headSha, requestedAtMs) {
  return evidence.reviews.filter(
    (review) =>
      reviewer.botLogins.includes(review.user?.login) &&
      review.state !== 'PENDING' &&
      review.state !== 'DISMISSED' &&
      (laterThan(review.submitted_at, sinceMs) ||
        // GitHub timestamps have 1-second resolution; treat an exact-head review in the same second as post-request.
        (review.commit_id === headSha && laterThan(review.submitted_at, requestedAtMs))),
  );
}

function hasReviewSummaryOrVerdict(review) {
  return Boolean(review.body?.trim()) || review.state === 'APPROVED' || review.state === 'CHANGES_REQUESTED';
}

// Sourcery can finish before Actions even queues the source workflow. Only reuse a review
// tied to this app, PR and commit, allowing the usual clock slack around the source event.
function isEarlySourceryReview(reviewer, check, evidence, headSha, requestedAtMs) {
  return (
    reviewer.id === 'sourcery' &&
    check.app?.slug === 'sourcery-ai' &&
    reviewer.checkRun.success.includes(check.conclusion) &&
    check.head_sha === headSha &&
    !evidence.reviews.some(
      (review) =>
        review.commit_id === headSha && review.state === 'DISMISSED' && reviewer.botLogins.includes(review.user?.login),
    ) &&
    check.pull_requests?.some((pull) => pull.number === evidence.prNumber) &&
    laterThan(check.completed_at, Math.max(evidence.pullCreatedAtMs, requestedAtMs - CLOCK_SLACK_MS))
  );
}

/**
 * What one reviewer has done for commit `headSha` since `sinceMs`: 'success', 'failed' or 'pending'.
 * Evidence includes the PR identity and its issue comments, reviews and head check runs.
 */
export function evaluateReviewer(reviewer, evidence, sinceMs, headSha, requestedAtMs) {
  if (reviewer.reviewCountsAsSuccess) {
    const reviews = reviewsSince(reviewer, evidence, sinceMs, headSha, requestedAtMs).filter(hasReviewSummaryOrVerdict);
    if (reviews.some((review) => !reviewer.failureReview?.test(review.body ?? ''))) return 'success';
    if (reviews.length > 0) return 'failed';
  }

  const comments = evidence.issueComments.filter(
    (comment) =>
      reviewer.botLogins.includes(comment.user?.login) && laterThan(comment.updated_at ?? comment.created_at, sinceMs),
  );
  const reviewsHead = (body) => reviewer.successComment.test(body) && body.includes(`commit/${headSha}`);
  if (reviewer.successComment && comments.some((comment) => reviewsHead(comment.body ?? ''))) {
    return 'success';
  }
  if (
    reviewer.failureComment &&
    comments.some((comment) => reviewer.failureComment.test((comment.body ?? '').slice(0, NOTICE_HEAD_LENGTH)))
  ) {
    return 'failed';
  }

  const checks = reviewer.checkRun
    ? evidence.checkRuns.filter(
        (check) =>
          reviewer.checkRun.name.test(check.name) &&
          check.status === 'completed' &&
          (laterThan(check.completed_at ?? check.started_at, sinceMs) ||
            isEarlySourceryReview(reviewer, check, evidence, headSha, requestedAtMs)),
      )
    : [];
  if (checks.some((check) => reviewer.checkRun.failure.includes(check.conclusion))) return 'failed';
  if (checks.some((check) => reviewer.checkRun.success.includes(check.conclusion))) return 'success';
  return 'pending';
}

const persistedStatuses = new Set(['running', 'reviewed', 'deferred', 'exhausted']);
const attemptOutcomes = new Set(['success', ...Object.keys(OUTCOME_REASONS)]);
const validTimestamp = (value) => typeof value === 'string' && Number.isFinite(Date.parse(value));

function validAttempt(attempt, reviewerIds) {
  return (
    reviewerIds.has(attempt?.id) &&
    validTimestamp(attempt.since) &&
    (attempt.outcome === undefined || attemptOutcomes.has(attempt.outcome)) &&
    (attempt.triggered === undefined || typeof attempt.triggered === 'boolean') &&
    (attempt.triggerCommentId === undefined || Number.isSafeInteger(attempt.triggerCommentId))
  );
}

export function parseState(commentBody, reviewers = REVIEWERS) {
  const start = commentBody.indexOf(MARKER_PREFIX);
  const end = commentBody.indexOf(MARKER_SUFFIX, start);
  if (start < 0 || end < 0) return undefined;
  try {
    const state = JSON.parse(commentBody.slice(start + MARKER_PREFIX.length, end));
    if (!persistedStatuses.has(state?.status) || !validTimestamp(state.startedAt)) return undefined;
    if (typeof state.sha !== 'string' || !/^[0-9a-f]{40}$/.test(state.sha)) return undefined;
    if (state.evidenceSince !== undefined && !validTimestamp(state.evidenceSince)) return undefined;
    if (state.workflowRequestedAt !== undefined && !validTimestamp(state.workflowRequestedAt)) return undefined;
    const reviewerIds = new Set(reviewers.map((reviewer) => reviewer.id));
    if (state.status === 'reviewed' && !reviewerIds.has(state.reviewedBy)) return undefined;
    if (!Array.isArray(state.attempts) || !state.attempts.every((attempt) => validAttempt(attempt, reviewerIds)))
      return undefined;
    if (
      state.askLast !== undefined &&
      (!Array.isArray(state.askLast) || !state.askLast.every((id) => reviewerIds.has(id)))
    )
      return undefined;
    return state;
  } catch {
    return undefined;
  }
}

/** One line for the PR comment and the job summary. */
export function statusLine(state, reviewers = REVIEWERS) {
  const nameOf = (id) => reviewers.find((reviewer) => reviewer.id === id)?.name ?? id;
  const commit = `commit ${String(state.sha).slice(0, SHORT_SHA_LENGTH)}`;
  if (state.status === 'inactive') return `No active AI review for ${commit}. Nothing posted.`;
  if (state.status === 'duplicate')
    return `AI review: ${commit} was already handled; this duplicate run posted nothing.`;
  if (state.status === 'superseded') {
    return `AI review: ${commit} is no longer the PR head; the run for the newer commit reviews it. Nothing posted.`;
  }
  if (state.status === 'running') {
    const latest = state.attempts.at(-1);
    return latest ? `AI review of ${commit}: waiting for ${nameOf(latest.id)}.` : `AI review of ${commit}: starting.`;
  }
  if (state.status === 'reviewed') return `AI review of ${commit}: reviewed by ${nameOf(state.reviewedBy)}.`;
  const reasons = state.attempts
    .map((attempt) => `${nameOf(attempt.id)} ${OUTCOME_REASONS[attempt.outcome] ?? 'did not finish'}`)
    .join('; ');
  const tried = reasons ? ` (${reasons})` : '';
  if (state.status === 'deferred') {
    return `AI review of ${commit} deferred: no reviewer was available${tried}. No review was completed. ${RETRY_HINT}`;
  }
  return `AI review of ${commit} failed: a reviewer could not be asked${tried}. See the workflow log. ${RETRY_HINT}`;
}

/** Only a workflow fault fails the job; a reviewer quota or timeout is a visible, non-failing deferral. */
export function exitCodeFor(state) {
  return state.status === 'exhausted' ? 1 : 0;
}

export function renderState(state, reviewers = REVIEWERS) {
  return `${MARKER_PREFIX}${JSON.stringify(state)}${MARKER_SUFFIX}\n${statusLine(state, reviewers)}`;
}

class SupersededError extends Error {}

/** Asks a reviewer; for a comment trigger, returns the id of the posted comment. */
async function trigger(triggerClient, number, reviewer) {
  if (reviewer.trigger.kind === 'comment') {
    return (await triggerClient.createComment(number, reviewer.trigger.body))?.id;
  }
  // Remove first so a leftover label still produces a fresh "labeled" event.
  await triggerClient.removeLabel(number, reviewer.trigger.label);
  await triggerClient.addLabel(number, reviewer.trigger.label);
}

/**
 * Drives one head commit of a pull request to a single completed review, or to "deferred" (every reviewer was
 * limited or silent) or "exhausted" (a reviewer could not be asked). The state comment is keyed by `headSha`: a new
 * commit starts a new rotation, and a run for a commit that is no longer the PR head returns "superseded" without
 * writing anything. A run for a commit already handled returns "duplicate", unless `retry` re-asks a deferred or
 * exhausted one. A single pass hands pending requests back to the scheduler. A resume-only pass can only
 * advance the saved rotation for this head.
 * `client` reads and keeps the state comment; `triggerClient` adds labels and posts and deletes request comments (the
 * token that triggers reviewers, see CONTRIBUTING.md). `now` and `sleep` are injectable for tests.
 */
export async function runRotation({
  client,
  triggerClient = client,
  prNumber,
  headSha,
  initialPull,
  workflowRequestedAt,
  retry = false,
  singlePass = false,
  resumeOnly = false,
  reviewers = REVIEWERS,
  now = () => Date.now(),
  sleep = (milliseconds) => new Promise((resolve) => setTimeout(resolve, milliseconds)),
  log = () => {},
  pollIntervalSeconds = POLL_INTERVAL_SECONDS,
  settleSeconds = SETTLE_SECONDS,
  totalBudgetMinutes = TOTAL_BUDGET_MINUTES,
}) {
  const enabled = enabledReviewers(reviewers);
  if (enabled.length === 0) throw new Error('No AI reviewer is enabled in REVIEWERS.');
  const reviewerOf = (attempt) => attempt && reviewers.find((candidate) => candidate.id === attempt.id);

  let requestedAtMs = Date.parse(workflowRequestedAt);
  // Submitted reviews' definitive comment classifications are shared by all polls in this rotation.
  const newInlineComments = new Map();
  const emptyCommentLookups = new Map();
  // An inline review can appear before its comments. A later job must not renew the wait for that review.
  const commentDeadlines = new Map();
  const pollIntervalMs = pollIntervalSeconds * 1000;
  async function verdictFor(reviewer, evidence, sinceMs, waitUntil) {
    const verdict = evaluateReviewer(reviewer, evidence, sinceMs, headSha, requestedAtMs);
    if (verdict !== 'pending' || !reviewer.reviewCountsAsSuccess) return verdict;
    let waitingForComments = false;
    for (const review of reviewsSince(reviewer, evidence, sinceMs, headSha, requestedAtMs)) {
      if (review.state !== 'COMMENTED' || !Number.isSafeInteger(review.id)) continue;
      if (!newInlineComments.has(review.id)) {
        const lookup = emptyCommentLookups.get(review.id);
        const expiresAt = Math.min(
          waitUntil,
          commentDeadlines.get(review.id) ?? now() + reviewer.timeoutMinutes * 60_000,
        );
        if (lookup && now() < Math.min(lookup.retryAt, expiresAt)) {
          waitingForComments = true;
          continue;
        }
        const hasNewComment = await client.hasTopLevelReviewComment(prNumber, review.id);
        if (hasNewComment === undefined && now() < expiresAt) {
          commentDeadlines.set(review.id, expiresAt);
          emptyCommentLookups.set(review.id, { retryAt: now() + pollIntervalMs });
          waitingForComments = true;
          continue;
        }
        newInlineComments.set(review.id, hasNewComment ?? false);
        emptyCommentLookups.delete(review.id);
      }
      if (newInlineComments.get(review.id)) return 'success';
    }
    return waitingForComments ? 'pending-comments' : verdict;
  }

  // Every write first confirms this run's commit is still the PR head, so a superseded run never posts.
  async function headPull(snapshot) {
    const pull = snapshot ?? (await client.getPull(prNumber));
    if (pull.head.sha !== headSha) throw new SupersededError();
    return pull;
  }
  async function releaseLabel(reviewer) {
    if (reviewer?.trigger.kind !== 'label') return;
    await headPull();
    try {
      await triggerClient.removeLabel(prNumber, reviewer.trigger.label);
    } catch (error) {
      // A subsequent trigger removes any leftover label before adding it again.
      log(`Removing the request label for ${reviewer.name} failed: ${error.message}`);
    }
  }
  // Called once an attempt has settled: the reviewer has already read its request, and no verdict reads the request
  // comment, so deleting it only removes timeline noise. A failed delete is logged, never fatal.
  async function releaseAttempt(attempt, issueComments) {
    const reviewer = reviewerOf(attempt);
    await releaseLabel(reviewer);
    if (reviewer?.trigger.kind !== 'comment') return;
    let triggerCommentId = attempt?.triggerCommentId;
    if (!triggerCommentId && attempt) {
      const comments = issueComments ?? (await client.listIssueComments(prNumber));
      triggerCommentId = findTriggerComment(comments, reviewer, Date.parse(attempt.since))?.id;
    }
    if (!triggerCommentId) return;
    await headPull();
    try {
      await triggerClient.deleteComment(triggerCommentId);
    } catch (error) {
      // The request was already sent. Leaving its comment visible cannot change the review result.
      log(`Deleting the request comment for ${reviewer.name} failed: ${error.message}`);
    }
    delete attempt.triggerCommentId;
  }

  async function rotate() {
    const pull = await headPull(initialPull);
    const comments = await client.listIssueComments(prNumber);
    const stateComment = comments.find(
      (comment) => comment.user?.login === GITHUB_ACTIONS_LOGIN && comment.body?.includes(MARKER_PREFIX),
    );
    const stored = stateComment ? parseState(stateComment.body, reviewers) : undefined;
    if (resumeOnly && stored?.sha !== headSha) return { status: 'inactive', sha: headSha };
    // A rotation for this commit that began longer ago than the budget (a PR flipped back to draft and made ready
    // much later, say) would only be marked deferred on resume; it starts again instead, still counting a review
    // completed since the old start that a stopped run did not record.
    const staleRunning =
      stored?.sha === headSha &&
      stored.status === 'running' &&
      now() >= Date.parse(stored.startedAt) + totalBudgetMinutes * 60_000;
    // Scheduled checks may settle an expired attempt but must never begin a fresh rotation.
    if (stored?.sha === headSha && (resumeOnly || !staleRunning)) {
      if (stored.status === 'running') return drive(stored, stateComment, { pull, comments });
      if (resumeOnly || !retry || stored.status === 'reviewed')
        return { status: 'duplicate', sha: headSha, handled: stored.status };
    }
    if (!retry) {
      // A newer push during the wait makes headPull throw, so that push's run asks the reviewer instead.
      await sleep(settleSeconds * 1000);
      await headPull();
    }
    if (stored?.status === 'running') {
      // A cancelled run can leave its label behind (it would fire on an unrelated label event) or its request comment.
      await releaseAttempt(
        stored.attempts.find((attempt) => !attempt.outcome),
        comments,
      );
    }
    return drive(
      {
        sha: headSha,
        startedAt: new Date(now()).toISOString(),
        status: 'running',
        attempts: [],
        ...(validTimestamp(workflowRequestedAt) ? { workflowRequestedAt } : {}),
        askLast: carriedAskLast(stored),
        ...(staleRunning ? { evidenceSince: stored.evidenceSince ?? stored.startedAt } : {}),
      },
      stateComment,
    );
  }

  // The PR keeps one state comment, edited in place for each new head commit.
  async function drive(initialState, initialComment, snapshot) {
    let state = initialState;
    let comment = initialComment;
    if (state.workflowRequestedAt) requestedAtMs = Date.parse(state.workflowRequestedAt);
    for (const [id, expiresAt] of Object.entries(state.commentDeadlines ?? {})) {
      if (Number.isSafeInteger(Number(id)) && Number.isFinite(expiresAt)) commentDeadlines.set(Number(id), expiresAt);
    }
    let savedBody = comment?.body;
    async function save() {
      if (singlePass && state.status === 'running' && commentDeadlines.size)
        state.commentDeadlines = Object.fromEntries(commentDeadlines);
      const body = renderState(state, reviewers);
      if (body === savedBody) return state;
      await headPull();
      if (comment) await client.updateComment(comment.id, body);
      else comment = await client.createComment(prNumber, body);
      savedBody = body;
      return state;
    }
    async function finish(status, reviewedBy) {
      state = { ...state, status, ...(reviewedBy ? { reviewedBy } : {}) };
      delete state.commentDeadlines;
      await save();
      // A reviewed commit needs nothing more, so its status is collapsed; the job summary repeats it. A deferred or
      // exhausted status asks someone to retry, so it stays expanded, even if an earlier commit's status was collapsed.
      const reviewed = status === 'reviewed';
      try {
        if (reviewed) await client.minimizeComment(comment.node_id);
        else await client.unminimizeComment(comment.node_id);
      } catch (error) {
        // The merge gate reads the saved status from the comment body regardless of its display state.
        log(`${reviewed ? 'Collapsing' : 'Expanding'} the status comment failed: ${error.message}`);
      }
      return state;
    }
    // Deferred when every reviewer was limited or silent; exhausted (a workflow fault) when one could not be asked.
    const endStatus = () =>
      state.attempts.some((attempt) => attempt.outcome === 'untriggered') ? 'exhausted' : 'deferred';

    const deadline = Date.parse(state.startedAt) + totalBudgetMinutes * 60_000;
    for (;;) {
      // Immediately resumed jobs already read the head and comments. Every later pass needs fresh evidence.
      const pull = snapshot?.pull ?? (await headPull());
      const current = state.attempts.find((attempt) => !attempt.outcome);
      const currentReviewer = reviewerOf(current);
      if (!isEligible(pull)) {
        log(`PR ${prNumber} is no longer eligible; stopping.`);
        // Keep the attempt resumable if the PR becomes ready again, but remove its visible trigger.
        const hadRequest = current?.triggerCommentId;
        await releaseAttempt(current);
        if (hadRequest && !current.triggerCommentId) await save();
        return state;
      }
      const evidence = {
        prNumber,
        pullCreatedAtMs: Date.parse(pull.created_at),
        issueComments: snapshot?.comments ?? (await client.listIssueComments(prNumber)),
        // A review of an earlier commit does not cover this one.
        reviews: (await client.listReviews(prNumber)).filter(
          (review) => !review.commit_id || review.commit_id === headSha,
        ),
        checkRuns: await client.listCheckRuns(headSha),
      };
      snapshot = undefined;
      // Only a review with an explicit head commit can count from before this rotation started.
      const rotationStartMs = Date.parse(state.evidenceSince ?? state.startedAt) - CLOCK_SLACK_MS;

      // Never two: a completed review from any enabled or previously requested reviewer ends the rotation.
      const attemptedIds = new Set(
        state.attempts.filter((attempt) => attempt.outcome !== 'untriggered').map((attempt) => attempt.id),
      );
      const scannable = reviewers.filter((reviewer) => reviewer.enabled || attemptedIds.has(reviewer.id));
      let waitingForOtherReview = false;
      for (const reviewer of scannable) {
        if (reviewer.id === current?.id) continue;
        const previous = state.attempts.find((attempt) => attempt.id === reviewer.id);
        const waitUntil = previous
          ? Math.min(deadline, Date.parse(previous.since) + CLOCK_SLACK_MS + reviewer.timeoutMinutes * 60_000)
          : deadline;
        const verdict = await verdictFor(reviewer, evidence, rotationStartMs, waitUntil);
        waitingForOtherReview ||= verdict === 'pending-comments';
        if (verdict !== 'success') continue;
        if (current) {
          current.outcome = 'superseded';
          await releaseAttempt(current, evidence.issueComments);
        }
        return finish('reviewed', reviewer.id);
      }

      // An attempt resumed without `triggered` comes from a run cancelled around its trigger call, so the request may
      // have gone out. It is waited out like a sent one: asking the next reviewer at once could post two reviews.
      if (current) {
        const reviewer = currentReviewer;
        const sinceMs = Date.parse(current.since);
        const timeout = sinceMs + CLOCK_SLACK_MS + reviewer.timeoutMinutes * 60_000;
        const verdict = await verdictFor(reviewer, evidence, sinceMs, Math.min(timeout, deadline));
        const timedOut = now() >= timeout;
        if (verdict === 'success') {
          current.outcome = 'success';
          await releaseAttempt(current, evidence.issueComments);
          return finish('reviewed', reviewer.id);
        }
        if ((verdict === 'pending' || verdict === 'pending-comments') && !timedOut && now() < deadline) {
          if (singlePass) return save();
          await sleep(pollIntervalMs);
          continue;
        }
        current.outcome = verdict === 'failed' ? 'failed' : 'timeout';
        log(`${reviewer.name} ${current.outcome}.`);
        await releaseAttempt(current, evidence.issueComments);
        await save();
      }

      const askable = enabled.filter((reviewer) => canRequestReviewer(reviewer, pull, now()));
      const next = nextReviewer(prNumber, state.attempts, askable, state.askLast);
      if (waitingForOtherReview && now() < deadline) {
        if (singlePass) return save();
        await sleep(pollIntervalMs);
        continue;
      }
      if (!next || now() >= deadline) return finish(endStatus());
      // Record the attempt before triggering, so a rerun never triggers the same reviewer twice.
      const attempt = { id: next.id, since: new Date(now() - CLOCK_SLACK_MS).toISOString() };
      state.attempts.push(attempt);
      await save();
      log(`Asking ${next.name}.`);
      await headPull();
      let triggerCommentId;
      try {
        triggerCommentId = await trigger(triggerClient, prNumber, next);
      } catch (error) {
        if (next.trigger.kind === 'comment') {
          const accepted = findTriggerComment(
            await client.listIssueComments(prNumber),
            next,
            Date.parse(attempt.since),
          );
          if (accepted) {
            log(`Asking ${next.name} failed (${error.message}), but the request comment was posted.`);
            attempt.triggered = true;
            attempt.triggerCommentId = accepted.id;
            await save();
            if (singlePass) return state;
            continue;
          }
        } else if ((await headPull()).labels.some((label) => label.name === next.trigger.label)) {
          // Removing an accepted label cannot cancel the review it already requested.
          log(`Asking ${next.name} failed (${error.message}), but the request label is present.`);
          attempt.triggered = true;
          await save();
          if (singlePass) return state;
          continue;
        }
        // The request is known not to have gone out, so the next pass asks the next reviewer without waiting.
        log(`Asking ${next.name} failed: ${error.message}`);
        attempt.outcome = 'untriggered';
        await releaseLabel(next);
        await save();
        continue;
      }
      attempt.triggered = true;
      // Kept in the state so whichever run settles the attempt can delete the comment.
      if (triggerCommentId) attempt.triggerCommentId = triggerCommentId;
      await save();
      if (singlePass) return state;
    }
  }

  try {
    return await rotate();
  } catch (error) {
    if (!(error instanceof SupersededError)) throw error;
    log(`Commit ${headSha} is no longer the head of PR ${prNumber}; stopping without posting.`);
    return { status: 'superseded', sha: headSha };
  }
}

async function main() {
  const repository = process.env.GITHUB_REPOSITORY;
  const client = createClient({ token: process.env.GITHUB_TOKEN, repository });
  const prNumber = Number(process.env.REVIEW_PR_NUMBER);
  if (!Number.isSafeInteger(prNumber) || prNumber < 1) throw new Error('A valid REVIEW_PR_NUMBER is required.');
  const headSha = process.env.REVIEW_HEAD_SHA;
  if (!/^[0-9a-f]{40}$/.test(headSha ?? '')) throw new Error('A valid REVIEW_HEAD_SHA is required.');
  const pull = await client.getPull(prNumber);
  if (pull.head.repo?.full_name !== repository || !isEligible(pull)) return;
  // A personal or app token makes triggers come from a real user, which reviewers that ignore bots require.
  const triggerToken = process.env.AI_REVIEW_TRIGGER_TOKEN || process.env.GITHUB_TOKEN;
  const triggerClient = createClient({ token: triggerToken, repository });
  const state = await runRotation({
    client,
    triggerClient,
    prNumber,
    headSha,
    initialPull: pull,
    workflowRequestedAt: process.env.REVIEW_WORKFLOW_REQUESTED_AT,
    singlePass: true,
    resumeOnly: process.env.REVIEW_RESUME_ONLY === 'true',
    // A manual re-run of a deferred or failed rotation asks the reviewers again.
    retry: Number(process.env.GITHUB_RUN_ATTEMPT) > 1,
    log: (message) => console.log(String(message).replaceAll(/[\r\n]/g, ' ')),
  });
  const summary = statusLine(state);
  console.log(summary);
  if (process.env.GITHUB_STEP_SUMMARY) fs.appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${summary}\n`);
  process.exitCode = exitCodeFor(state);
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) await main();
