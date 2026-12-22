// GitLab CI checks for `.gitlab-ci.yml` and `*.gitlab-ci.yml`: commit and merge request text that a
// script hands to eval or inline code, includes from another project or URL on a mutable ref, and
// job images without a version tag.
import { isMap, isSeq } from 'yaml';
import type { YAMLMap } from 'yaml';
import type { FileFinding } from '../types/file-finding.js';
import {
  mapNode,
  parseCiDocuments,
  reportMutableImage,
  reportShellInjections,
  scriptStrings,
  sortFindings,
  stringNode,
} from './ci-shared.js';
import type { Report } from './ci-shared.js';
import { isGitlabCiFile } from '../../shared/config-file-names.js';

// Predefined variables whose text the commit author, branch creator or merge request author picks.
// GitLab passes them to the shell as environment variables, so only a second parse makes them code.
const untrustedVariable =
  /\$\{?(CI_COMMIT_(?:MESSAGE|TITLE|DESCRIPTION|AUTHOR|BRANCH|REF_NAME)|CI_MERGE_REQUEST_(?:TITLE|DESCRIPTION|SOURCE_BRANCH_NAME)|CI_EXTERNAL_PULL_REQUEST_SOURCE_BRANCH_NAME)(?!\w)/g;
// Top-level keys that configure the pipeline instead of defining a job.
const globalKeys = new Set(['include', 'stages', 'variables', 'workflow', 'spec', 'services', 'cache']);
const scriptKeys = ['before_script', 'script', 'after_script'];
const branchRefs = new Set(['main', 'master', 'head']);
const floatingComponentVersions = new Set(['~latest', 'main', 'master', 'head']);
const remoteUrl = /^https?:\/\//i;
const commitInUrl = /\/[0-9a-f]{40}(?:\/|$)/i;

// The root (global `before_script`, `image`), `default:` and every job, hidden `.template` jobs included.
function jobLikeMaps(root: YAMLMap): YAMLMap[] {
  const maps = [root];
  for (const { key, value } of root.items) {
    const name = stringNode(key)?.value;
    if (name && !globalKeys.has(name) && isMap(value)) maps.push(value);
  }
  return maps;
}

function reportRemote(include: YAMLMap | undefined, url: ReturnType<typeof stringNode>, report: Report): void {
  if (!url?.range || !remoteUrl.test(url.value) || url.value.includes('$') || commitInUrl.test(url.value)) return;
  if (include?.has('integrity')) return;
  report(
    'gitlab-ci-unpinned-include',
    url.range[0],
    `Remote include "${url.value}" is fetched again on every pipeline, so whoever controls that URL can change the jobs that run with this project's secrets. Add an \`integrity:\` hash, or include a pinned project ref instead.`,
  );
}

function reportProject(include: YAMLMap, report: Report): void {
  const project = stringNode(include.get('project', true));
  if (!project?.range || project.value.includes('$')) return;
  const refNode = include.get('ref', true);
  const ref = stringNode(refNode)?.value;
  if (refNode !== undefined && (ref === undefined || !branchRefs.has(ref.trim().toLowerCase()))) return;
  const where = ref === undefined ? 'has no `ref:`, so it follows the default branch' : `follows the branch "${ref}"`;
  report(
    'gitlab-ci-unpinned-include',
    project.range[0],
    `Include from project "${project.value}" ${where}, and anyone who can push there changes the jobs that run with this project's secrets. Pin \`ref:\` to a commit SHA or a protected tag.`,
  );
}

function reportComponent(include: YAMLMap, report: Report): void {
  const component = stringNode(include.get('component', true));
  if (!component?.range || component.value.includes('$')) return;
  const at = component.value.lastIndexOf('@');
  const version = at < 0 ? undefined : component.value.slice(at + 1).trim();
  if (version !== undefined && !floatingComponentVersions.has(version.toLowerCase())) return;
  const where = version === undefined ? 'has no version' : `uses the moving version "${version}"`;
  report(
    'gitlab-ci-unpinned-include',
    component.range[0],
    `CI/CD component "${component.value}" ${where}, so a new release changes the jobs that run with this project's secrets. Pin a released version or a commit SHA.`,
  );
}

function reportIncludes(node: unknown, report: Report): void {
  const items = isSeq(node) ? node.items : [node];
  for (const item of items) {
    const include = mapNode(item);
    if (!include) {
      reportRemote(undefined, stringNode(item), report);
      continue;
    }
    reportRemote(include, stringNode(include.get('remote', true)), report);
    reportProject(include, report);
    reportComponent(include, report);
  }
}

function checkGitlabCi(file: string, text: string): FileFinding[] {
  if (!isGitlabCiFile(file)) return [];
  const parsed = parseCiDocuments(text);
  if (!parsed) return [];
  const { roots, report, findings } = parsed;
  for (const root of roots) {
    reportIncludes(root.get('include', true), report);
    for (const job of jobLikeMaps(root)) {
      const scripts = scriptKeys.flatMap((key) => scriptStrings(job.get(key, true)));
      reportShellInjections(scripts, text, untrustedVariable, 'gitlab-ci-script-injection', report);
      reportMutableImage(job.get('image', true), 'gitlab-ci-unpinned-image', 'Job', report);
    }
  }
  return sortFindings(findings);
}

export { checkGitlabCi, isGitlabCiFile };
