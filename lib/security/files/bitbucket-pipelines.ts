// Bitbucket Pipelines checks for `bitbucket-pipelines.yml`: branch names that a step script hands to
// eval or inline code, and build images without a version tag.
import type { FileFinding } from '../types/file-finding.js';
import {
  listItemMaps,
  mapNode,
  parseCiDocuments,
  reportMutableImage,
  reportShellInjections,
  scriptStrings,
  sortFindings,
} from './ci-shared.js';
import { isBitbucketPipelinesFile } from '../../shared/config-file-names.js';

// The branch name reaches the shell as an environment variable; only a second parse makes it code.
const untrustedVariable = /\$\{?(BITBUCKET_BRANCH)(?!\w)/g;
const scriptKeys = ['script', 'after-script'];

function checkBitbucketPipelines(file: string, text: string): FileFinding[] {
  if (!isBitbucketPipelinesFile(file)) return [];
  const parsed = parseCiDocuments(text);
  if (!parsed) return [];
  const { roots, report, findings } = parsed;
  for (const root of roots) {
    reportMutableImage(root.get('image', true), 'bitbucket-pipelines-unpinned-image', 'Build', report);
    // Steps are `- step:` list items under default, branches, pull-requests, tags, custom,
    // parallel and stage entries.
    for (const item of listItemMaps(root)) {
      const step = mapNode(item.get('step', true));
      if (!step) continue;
      const scripts = scriptKeys.flatMap((key) => scriptStrings(step.get(key, true)));
      reportShellInjections(scripts, text, untrustedVariable, 'bitbucket-pipelines-script-injection', report);
      reportMutableImage(step.get('image', true), 'bitbucket-pipelines-unpinned-image', 'Step', report);
    }
  }
  return sortFindings(findings);
}

export { checkBitbucketPipelines, isBitbucketPipelinesFile };
