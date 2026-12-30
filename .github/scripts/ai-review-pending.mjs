import fs from 'node:fs';
import { pathToFileURL } from 'node:url';
import { createClient, isEligible, MARKER_PREFIX, parseState } from './ai-review-rotation.mjs';

// Only the check event can start a review. A delayed sweep can resume a saved request
// or record its final outcome, even after the original deadline.
export async function pendingReviews(client, repository) {
  const targets = [];
  for (const pull of await client.listOpenPulls()) {
    if (!isEligible(pull) || pull.head?.repo?.full_name !== repository) continue;
    const comments = await client.listIssueComments(pull.number);
    const marker = comments.find(
      (comment) => comment.user?.login === 'github-actions[bot]' && comment.body?.includes(MARKER_PREFIX),
    );
    const state = marker && parseState(marker.body);
    if (state?.status === 'running' && state.sha === pull.head.sha)
      targets.push({ number: pull.number, sha: state.sha });
  }
  return targets;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? '').href) {
  const repository = process.env.GITHUB_REPOSITORY;
  const client = createClient({ token: process.env.GITHUB_TOKEN, repository });
  const targets = await pendingReviews(client, repository);
  fs.appendFileSync(process.env.GITHUB_OUTPUT, `targets=${JSON.stringify(targets)}\n`);
}
