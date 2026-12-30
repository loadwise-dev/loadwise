// GitHub REST and GraphQL client helpers for `.github/scripts/ai-review-rotation.mjs`.
const GITHUB_READ_TIMEOUT_MS = 20_000;
const GITHUB_API_ORIGIN = 'https://api.github.com';

function isTopLevelReviewComment(comment) {
  return comment.in_reply_to_id === undefined || comment.in_reply_to_id === null;
}

function safeSegment(value, name) {
  const text = String(value ?? '');
  if (!text || text === '.' || text === '..' || text.includes('/') || text.includes('\\')) {
    throw new Error(`Invalid GitHub API ${name}.`);
  }
  return encodeURIComponent(text);
}

export function createClient({ token, repository, fetchImplementation = fetch }) {
  const repoMatch = /^([A-Za-z0-9_.-]+)\/([A-Za-z0-9_.-]+)$/.exec(String(repository ?? ''));
  if (!repoMatch || repoMatch[1] === '.' || repoMatch[1] === '..' || repoMatch[2] === '.' || repoMatch[2] === '..') {
    throw new Error('Invalid GitHub repository slug.');
  }
  const repoPrefix = `/repos/${encodeURIComponent(repoMatch[1])}/${encodeURIComponent(repoMatch[2])}`;
  const base = `${GITHUB_API_ORIGIN}${repoPrefix}`;
  async function send(method, url, body) {
    const target = new URL(url);
    if (target.origin !== GITHUB_API_ORIGIN) throw new Error('Untrusted GitHub API origin.');
    // Limit reads without treating a write that timed out after submission as a trigger that never went out.
    const signal = method === 'GET' ? AbortSignal.timeout(GITHUB_READ_TIMEOUT_MS) : undefined;
    const endpoint = `${method} ${target.href.replace(base, '')}`;
    try {
      const response = await fetchImplementation(target.href, {
        method,
        headers: {
          authorization: `Bearer ${token}`,
          accept: 'application/vnd.github+json',
          'x-github-api-version': '2022-11-28',
          'content-type': 'application/json',
        },
        body: body === undefined ? undefined : JSON.stringify(body),
        signal,
      });
      if (!response.ok) {
        const error = new Error(`${endpoint} failed with ${response.status}`);
        error.status = response.status;
        throw error;
      }
      return response.status === 204 ? undefined : await response.json();
    } catch (error) {
      if (signal?.aborted && signal.reason?.name === 'TimeoutError')
        throw new Error(`${endpoint} timed out after ${GITHUB_READ_TIMEOUT_MS}ms`, { cause: error });
      throw error;
    }
  }
  const request = (method, endpointPath, body) => {
    if (
      typeof endpointPath !== 'string' ||
      !endpointPath.startsWith('/') ||
      endpointPath.startsWith('//') ||
      /(?:^|\/)\.\.(?:\/|$|\?)/.test(endpointPath)
    ) {
      throw new Error('Invalid GitHub API path.');
    }
    const target = new URL(`${base}${endpointPath}`);
    if (target.origin !== GITHUB_API_ORIGIN || !target.pathname.startsWith(`${repoPrefix}/`)) {
      throw new Error('GitHub API path escaped repository scope.');
    }
    return send(method, target.href, body);
  };
  async function graphql(query, variables) {
    const payload = await send('POST', `${GITHUB_API_ORIGIN}/graphql`, { query, variables });
    if (payload.errors?.length) throw new Error(`GraphQL failed: ${payload.errors[0].message}`);
    return payload.data;
  }
  async function* pages(endpointPath, pick = (page) => page) {
    const separator = endpointPath.includes('?') ? '&' : '?';
    for (let page = 1; ; page += 1) {
      const batch = pick(await request('GET', `${endpointPath}${separator}per_page=100&page=${page}`));
      yield batch;
      if (batch.length < 100) return;
    }
  }
  async function paginate(endpointPath, pick) {
    const items = [];
    for await (const batch of pages(endpointPath, pick)) items.push(...batch);
    return items;
  }
  return {
    listOpenPulls: () => paginate('/pulls?state=open'),
    getPull: (number) => request('GET', `/pulls/${safeSegment(number, 'pull number')}`),
    listIssueComments: (number) => paginate(`/issues/${safeSegment(number, 'issue number')}/comments`),
    listReviews: (number) => paginate(`/pulls/${safeSegment(number, 'pull number')}/reviews`),
    async hasTopLevelReviewComment(number, reviewId) {
      let hasReplies = false;
      const pull = safeSegment(number, 'pull number');
      const review = safeSegment(reviewId, 'review id');
      for await (const comments of pages(`/pulls/${pull}/reviews/${review}/comments`)) {
        if (comments.some(isTopLevelReviewComment)) return true;
        hasReplies ||= comments.length > 0;
      }
      // An empty result can precede visibility of the submitted comments.
      return hasReplies ? false : undefined;
    },
    listCheckRuns: (sha) =>
      paginate(`/commits/${safeSegment(sha, 'commit sha')}/check-runs`, (page) => page.check_runs),
    createComment: (number, body) =>
      request('POST', `/issues/${safeSegment(number, 'issue number')}/comments`, { body }),
    updateComment: (commentId, body) =>
      request('PATCH', `/issues/comments/${safeSegment(commentId, 'comment id')}`, { body }),
    deleteComment: (commentId) => request('DELETE', `/issues/comments/${safeSegment(commentId, 'comment id')}`),
    // Collapses the comment in the PR timeline; its body stays readable through the API.
    minimizeComment: (nodeId) =>
      graphql(
        'mutation($subjectId: ID!) { minimizeComment(input: { subjectId: $subjectId, classifier: OUTDATED }) { clientMutationId } }',
        { subjectId: nodeId },
      ),
    unminimizeComment: (nodeId) =>
      graphql(
        'mutation($subjectId: ID!) { unminimizeComment(input: { subjectId: $subjectId }) { clientMutationId } }',
        {
          subjectId: nodeId,
        },
      ),
    addLabel: (number, label) =>
      request('POST', `/issues/${safeSegment(number, 'issue number')}/labels`, { labels: [label] }),
    async removeLabel(number, label) {
      try {
        await request('DELETE', `/issues/${safeSegment(number, 'issue number')}/labels/${safeSegment(label, 'label')}`);
      } catch (error) {
        if (error.status !== 404) throw error;
      }
    },
  };
}
