// GitHub REST and GraphQL client helpers for `.github/scripts/ai-review-rotation.mjs`.
const GITHUB_READ_TIMEOUT_MS = 20_000;

function isTopLevelReviewComment(comment) {
  return comment.in_reply_to_id === undefined || comment.in_reply_to_id === null;
}

export function createClient({ token, repository, fetchImplementation = fetch }) {
  const api = 'https://api.github.com';
  const base = `${api}/repos/${repository}`;
  async function send(method, url, body) {
    // Limit reads without treating a write that timed out after submission as a trigger that never went out.
    const signal = method === 'GET' ? AbortSignal.timeout(GITHUB_READ_TIMEOUT_MS) : undefined;
    const endpoint = `${method} ${url.replace(base, '')}`;
    try {
      const response = await fetchImplementation(url, {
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
  const request = (method, path, body) => send(method, `${base}${path}`, body);
  async function graphql(query, variables) {
    const payload = await send('POST', `${api}/graphql`, { query, variables });
    if (payload.errors?.length) throw new Error(`GraphQL failed: ${payload.errors[0].message}`);
    return payload.data;
  }
  async function* pages(path, pick = (page) => page) {
    const separator = path.includes('?') ? '&' : '?';
    for (let page = 1; ; page += 1) {
      const batch = pick(await request('GET', `${path}${separator}per_page=100&page=${page}`));
      yield batch;
      if (batch.length < 100) return;
    }
  }
  async function paginate(path, pick) {
    const items = [];
    for await (const batch of pages(path, pick)) items.push(...batch);
    return items;
  }
  return {
    getPull: (number) => request('GET', `/pulls/${number}`),
    listIssueComments: (number) => paginate(`/issues/${number}/comments`),
    listReviews: (number) => paginate(`/pulls/${number}/reviews`),
    async hasTopLevelReviewComment(number, reviewId) {
      let hasReplies = false;
      for await (const comments of pages(`/pulls/${number}/reviews/${reviewId}/comments`)) {
        if (comments.some(isTopLevelReviewComment)) return true;
        hasReplies ||= comments.length > 0;
      }
      // An empty result can precede visibility of the submitted comments.
      return hasReplies ? false : undefined;
    },
    listCheckRuns: (sha) => paginate(`/commits/${sha}/check-runs`, (page) => page.check_runs),
    createComment: (number, body) => request('POST', `/issues/${number}/comments`, { body }),
    updateComment: (commentId, body) => request('PATCH', `/issues/comments/${commentId}`, { body }),
    deleteComment: (commentId) => request('DELETE', `/issues/comments/${commentId}`),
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
    addLabel: (number, label) => request('POST', `/issues/${number}/labels`, { labels: [label] }),
    async removeLabel(number, label) {
      try {
        await request('DELETE', `/issues/${number}/labels/${encodeURIComponent(label)}`);
      } catch (error) {
        if (error.status !== 404) throw error;
      }
    },
  };
}
