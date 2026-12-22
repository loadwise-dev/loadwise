// The file-based security checks: `loadwise sec` runs them over the project folder next to the
// TypeScript analysis.
import fs from 'node:fs';
import path from 'node:path';
import { listProjectFiles, searchTrackedText, isEnvFileName } from './project-files.js';
import { checkSecrets, tokenSearchPattern } from './secrets.js';
import { checkDockerfile, hasLockfileBeside, isDockerfile } from './dockerfile.js';
import { checkCompose, isComposeFile } from './compose.js';
import { checkComponentMarkup } from './component-markup.js';
import { checkTemplateUrlBindings } from './template-url-bindings.js';
import { isServerTemplateFile } from './server-template-markup.js';
import { checkGithubActions, isGithubActionsFile } from './github-actions.js';
import { workflowRepositories } from './workflow-repository.js';
import type { WorkflowRepositories } from './workflow-repository.js';
import { checkCiPlatforms, isCiPlatformFile } from './ci-platforms.js';
import { checkKubernetes, isKubernetesCandidate, kubernetesRule } from './kubernetes.js';
import { checkWebServerConfig, isWebServerConfig } from './nginx.js';
import { checkHostingConfig, isHostingConfigFile } from './hosting-config.js';
import { checkPackageScripts, isPackageManifest } from './package-scripts.js';
import { checkTerraform, isTerraformFile } from './terraform.js';
import { checkJenkinsfile, isJenkinsfile } from './jenkinsfile.js';
import { isTestSource, testSourceReason } from '../file-context.js';
import { fileReviewReason } from './review-directive.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import * as examplesModule from '../../shared/rules/security/examples/files.js';
const examples: Record<string, readonly [string, string]> = examplesModule.default;
import type { ScanResult, SkippedFile } from '../../shared/types.js';
import type { FileFinding } from '../types/file-finding.js';
import type { PathPredicate } from '../types/project-files.js';
import type { LoadwiseSettings } from '../../shared/types/settings.js';
import { relativePosix } from '../../shared/system/posix-path.js';

const maxFileBytes = 1 << 20;
const binarySniffBytes = 8000;
const skippedExtensions = new Set(
  '.png .jpg .jpeg .gif .webp .ico .pdf .zip .gz .tgz .woff .woff2 .ttf .eot .mp3 .mp4 .wasm .map .lock .svg'.split(
    ' ',
  ),
);
const skippedNamePattern = /\.min\./i;
const skippedNames = new Set(['npm-shrinkwrap.json', 'package-lock.json', 'pnpm-lock.yaml', 'yarn.lock']);
const exampleLanguages: Record<string, string> = {
  'azure-pipelines-script-injection': 'yaml',
  'bitbucket-pipelines-script-injection': 'yaml',
  'bitbucket-pipelines-unpinned-image': 'yaml',
  'circleci-script-injection': 'yaml',
  'circleci-unpinned-image': 'yaml',
  'circleci-unpinned-orb': 'yaml',
  'committed-secret': 'dotenv',
  'compose-hardcoded-secret': 'yaml',
  'config-cors-credentials-any-origin': 'nginx',
  'config-unsafe-security-header': 'nginx',
  'github-actions-pull-request-target-checkout': 'yaml',
  'github-actions-script-injection': 'yaml',
  'github-actions-unpinned-action': 'yaml',
  'gitlab-ci-script-injection': 'yaml',
  'gitlab-ci-unpinned-image': 'yaml',
  'gitlab-ci-unpinned-include': 'yaml',
  'hosting-redirect-external-wildcard': 'json',
  'jenkinsfile-credential-interpolation': 'groovy',
  'jenkinsfile-script-injection': 'groovy',
  'kubernetes-privileged-container': 'yaml',
  'nginx-proxy-pass-request-host': 'nginx',
  'package-script-remote-code': 'json',
  'package-script-tls-verification-disabled': 'json',
  'template-javascript-url': 'html',
  'template-raw-html-binding': 'html',
  'terraform-admin-port-open-to-world': 'hcl',
  'terraform-database-publicly-accessible': 'hcl',
  'terraform-hardcoded-credential': 'hcl',
  'terraform-storage-bucket-public': 'hcl',
  'terraform-storage-encryption-disabled': 'hcl',
  'web-server-directory-listing': 'nginx',
  'web-server-legacy-tls': 'nginx',
  'web-server-version-exposed': 'nginx',
};
const componentFile = /\.(vue|svelte)$/i;
const isMarkupFile = (file: string) => componentFile.test(file) || isServerTemplateFile(file);
const yamlFile = /\.ya?ml$/i;

function kubernetesScanFilter(settings?: LoadwiseSettings, ignoredRules: readonly string[] = []): PathPredicate {
  const ignored = ignoredRules.includes(kubernetesRule);
  return (file) =>
    !ignored && yamlFile.test(file) && settings?.isRuleEnabled(kubernetesRule, process.cwd(), file) !== false;
}

function findingsFor(file: string, absolute: string, text: string, repository: FileRepository): FileFinding[] {
  return [
    ...checkSecrets(file, text, repository.repositories.relativePath(absolute, repository.scanRoot)),
    ...(isDockerfile(file) ? checkDockerfile(file, text, hasLockfileBeside(absolute)) : []),
    ...(isComposeFile(file) ? checkCompose(text, file) : []),
    ...(isGithubActionsFile(file) ? checkGithubActions(file, text, repository.repositories.workflow(absolute)) : []),
    ...checkCiPlatforms(file, text),
    ...(isTerraformFile(file) ? checkTerraform(text) : []),
    ...(isJenkinsfile(file) ? checkJenkinsfile(text) : []),
    ...(isWebServerConfig(file) ? checkWebServerConfig(text) : []),
    ...(isHostingConfigFile(file) ? checkHostingConfig(file, text) : []),
    ...(isPackageManifest(file) ? checkPackageScripts(file, text) : []),
  ];
}

function completeFinding(file: string, finding: FileFinding, reviewedReason: string | undefined) {
  const [code, note] = examples[finding.ruleId];
  const contextualReason =
    reviewedReason ?? finding.contextualReason ?? (isTestSource(file) ? testSourceReason : undefined);
  return {
    file,
    ...finding,
    ...(contextualReason && { contextualReason }),
    example: { language: exampleLanguages[finding.ruleId] ?? 'dockerfile', code, note },
  };
}

function isNamedConfigFile(absolute: string) {
  const baseName = path.basename(absolute);
  return (
    isEnvFileName(baseName) ||
    isDockerfile(baseName) ||
    isComposeFile(baseName) ||
    isGithubActionsFile(absolute) ||
    isCiPlatformFile(absolute) ||
    isTerraformFile(baseName) ||
    isJenkinsfile(baseName) ||
    // Relative, so folders above the project (a clone inside ~/nginx/) do not count.
    isWebServerConfig(reportPath(absolute)) ||
    isHostingConfigFile(baseName)
  );
}

// package.json is read for its scripts but does not by itself make a folder a security scan target.
function isScannedConfigFile(absolute: string) {
  return isNamedConfigFile(absolute) || isPackageManifest(absolute);
}

function isSkippedFile(absolute: string) {
  const baseName = path.basename(absolute);
  return (
    skippedNames.has(baseName) ||
    skippedNamePattern.test(baseName) ||
    skippedExtensions.has(path.extname(baseName).toLowerCase()) ||
    absolute.split(path.sep).includes('node_modules')
  );
}

function includesMarkupCheck(file: string, shouldCheckMarkup: PathPredicate | undefined): boolean {
  return isMarkupFile(file) && shouldCheckMarkup?.(file) !== false;
}

const templateAnalysisNames = {
  raw: 'raw HTML template analysis',
  url: 'template URL binding analysis',
  both: 'raw HTML template analysis and template URL binding analysis',
};

function templateChecksFor(file: string, shouldCheckMarkup?: PathPredicate, shouldCheckUrlBindings?: PathPredicate) {
  const raw = includesMarkupCheck(file, shouldCheckMarkup);
  const urls = componentFile.test(file) && shouldCheckUrlBindings?.(file) !== false;
  return { raw, urls, readCheck: raw && urls ? 'both' : raw ? 'raw' : urls ? 'url' : undefined } as const;
}

// The scan's repository facts and the requested root that holds the file, which places it outside a repository.
interface FileRepository {
  repositories: WorkflowRepositories;
  scanRoot: string | undefined;
}

const lockFileName = 'actions.lock';
const workflowsFolder = path.join('.github', 'workflows');

interface ProjectFileScan {
  isChangedFile?: PathPredicate;
  isIgnored?: (file: string, subtree?: boolean) => boolean;
  includeUntracked?: boolean;
  shouldCheckMarkup?: PathPredicate;
  shouldCheckUrlBindings?: PathPredicate;
  shouldCheckKubernetes?: PathPredicate;
}

// In git, candidate files come from the file checks and the token search. Outside git every file is eligible.
function filesToRead(
  root: string,
  {
    isChangedFile,
    isIgnored,
    includeUntracked,
    shouldCheckMarkup,
    shouldCheckUrlBindings,
    shouldCheckKubernetes = kubernetesScanFilter(),
  }: ProjectFileScan,
  unverifiedPaths: Set<string>,
  lockFiles: Map<string, string>,
) {
  const {
    files,
    tracked,
    topLevelFiles,
    exclusions,
    trackedDirectories,
    unsafeTrackedDirectories,
    unverifiedTrackedFiles,
  } = listProjectFiles(root, isIgnored, includeUntracked);
  for (const file of unverifiedTrackedFiles ?? []) {
    if (isSkippedFile(file) || isChangedFile?.(file) === false) continue;
    unverifiedPaths.add(reportPath(file));
  }
  const topLevelConfig = topLevelFiles.filter(isScannedConfigFile);
  const readPath = (file: string) => {
    const parent = trackedDirectories?.get(path.dirname(file));
    return parent ? path.join(parent, path.basename(file)) : file;
  };
  // Only a lock file the scan itself may read (tracked, or untracked when requested) pins workflow actions.
  for (const file of files)
    if (path.basename(file) === lockFileName && path.dirname(path.resolve(file)).endsWith(workflowsFolder))
      lockFiles.set(path.resolve(file), readPath(file));
  function readable(selected: readonly string[]) {
    return selected.filter((file) => !isSkippedFile(file)).map((file) => [file, readPath(file)] as const);
  }
  if (isChangedFile) {
    // A changed-file scan already has a small candidate set and needs no repository-wide token
    // search.
    return readable([...files, ...topLevelConfig].filter((file) => isChangedFile(file)));
  }
  if (!tracked) return readable(files);
  if (!files.length) return readable(topLevelConfig);
  // The grep prefilter can inspect other index paths. Use only the validated candidates instead
  // when any tracked parent could resolve outside this workspace.
  const withTokens = unsafeTrackedDirectories ? undefined : searchTrackedText(root, tokenSearchPattern, exclusions);
  // A failed prefilter gives no information about the files it would have matched.
  const projectFiles = withTokens
    ? files.filter(
        (absolute) =>
          isScannedConfigFile(absolute) ||
          shouldCheckKubernetes(absolute) ||
          withTokens.has(absolute) ||
          includesMarkupCheck(absolute, shouldCheckMarkup) ||
          (componentFile.test(absolute) && shouldCheckUrlBindings?.(absolute) !== false),
      )
    : files;
  return readable([...projectFiles, ...topLevelConfig]);
}

function reportPath(absolute: string): string {
  return relativePosix(process.cwd(), absolute);
}

function recordFileSkip(skippedFiles: Map<string, SkippedFile>, file: string, reason: string): void {
  if (skippedFiles.has(file)) return;
  skippedFiles.set(file, { file, reason });
  console.error(terminalSafe(`Note: ${file}: ${reason}`));
}

function readScannedFile(
  absolute: string,
  noteSkip: (reason: string) => void,
  templateCheck?: keyof typeof templateAnalysisNames,
) {
  const markupKind = isServerTemplateFile(absolute) ? 'Template' : 'Component';
  try {
    const stat = fs.lstatSync(absolute, { throwIfNoEntry: false });
    if (!stat?.isFile()) return undefined;
    if (stat.size > maxFileBytes) {
      if (templateCheck) noteSkip(`${markupKind} exceeds the 1 MiB analysis limit.`);
      return undefined;
    }
    const buffer = fs.readFileSync(absolute);
    return buffer.subarray(0, binarySniffBytes).includes(0) ? undefined : buffer.toString('utf8');
  } catch {
    // One locked or unreadable file is reported as skipped instead of stopping the whole scan.
    noteSkip(
      templateCheck
        ? `${markupKind} could not be read during ${templateAnalysisNames[templateCheck]}.`
        : 'File could not be read during security file analysis.',
    );
    return undefined;
  }
}

// The probe only decides whether Security has files to scan, so an unreadable YAML file counts as
// no Kubernetes candidate instead of failing the editor or pillar probe.
function ignoreUnreadable(): void {}

function hasInfrastructureFiles(root: string) {
  const { files, topLevelFiles, unverifiedTrackedFiles = [] } = listProjectFiles(root);
  return [...files, ...topLevelFiles, ...unverifiedTrackedFiles].some(
    (file) =>
      !isSkippedFile(file) &&
      (isNamedConfigFile(file) ||
        isMarkupFile(file) ||
        (yamlFile.test(file) && isKubernetesCandidate(readScannedFile(file, ignoreUnreadable) ?? ''))),
  );
}

// Selected workspaces can share repository-level configuration files.
function scanProjectFiles(roots: readonly string[], scope: ProjectFileScan = {}): ScanResult {
  const unverifiedPaths = new Set<string>();
  const lockFiles = new Map<string, string>();
  const entries = roots.flatMap((root) => filesToRead(root, scope, unverifiedPaths, lockFiles));
  return scanFiles(entries, scope, unverifiedPaths, workflowRepositories(lockFiles), roots);
}

// The deepest requested root that holds the file.
function scanRootOf(absolute: string, roots: readonly string[]): string | undefined {
  return roots
    .map((root) => path.resolve(root))
    .filter((root) => {
      const relative = path.relative(root, absolute);
      return !relative.startsWith('..') && !path.isAbsolute(relative);
    })
    .sort((left, right) => right.length - left.length)[0];
}

function scanDockerfiles(paths: readonly string[], isIgnored?: PathPredicate): ScanResult {
  const files = paths.map((file) => path.resolve(file));
  for (const file of files) {
    if (!isDockerfile(path.basename(file)) || !fs.lstatSync(file, { throwIfNoEntry: false })?.isFile())
      throw new Error('Expected an existing Dockerfile: ' + file);
  }
  return scanFiles(
    files.filter((file) => !isIgnored?.(file) && !isSkippedFile(file)).map((file) => [file, file] as const),
    { shouldCheckMarkup: () => false, shouldCheckKubernetes: () => false },
  );
}

function scanFiles(
  entries: readonly (readonly [string, string])[],
  { shouldCheckMarkup, shouldCheckUrlBindings, shouldCheckKubernetes = kubernetesScanFilter() }: ProjectFileScan,
  unverifiedPaths = new Set<string>(),
  repositories = workflowRepositories(),
  roots: readonly string[] = [],
): ScanResult {
  const findings: ReturnType<typeof completeFinding>[] = [];
  const skippedFiles = new Map<string, SkippedFile>();
  let scannedFiles = 0;
  for (const [absolute, readPath] of new Map(entries)) {
    const file = reportPath(absolute);
    const checks = templateChecksFor(absolute, shouldCheckMarkup, shouldCheckUrlBindings);
    const noteSkip = (reason: string) => recordFileSkip(skippedFiles, file, reason);
    const text = readScannedFile(readPath, noteSkip, checks.readCheck);
    if (text === undefined) continue;
    unverifiedPaths.delete(file);
    scannedFiles++;
    const repository = { repositories, scanRoot: scanRootOf(absolute, roots) };
    const fileFindings = findingsFor(file, absolute, text, repository);
    if (checks.urls) fileFindings.push(...checkTemplateUrlBindings(file, text, noteSkip));
    const configuration = checks.raw ? checkComponentMarkup(file, text) : undefined;
    if (configuration) {
      fileFindings.push(...configuration.findings);
      if (configuration.skipReason) recordFileSkip(skippedFiles, file, configuration.skipReason);
    }
    const kubernetes = shouldCheckKubernetes(absolute) ? checkKubernetes(text) : undefined;
    if (kubernetes) {
      fileFindings.push(...kubernetes.findings);
      if (kubernetes.coverageNote) console.error(terminalSafe(`Note: ${file}: ${kubernetes.coverageNote}`));
    }
    if (!fileFindings.length) continue;
    const review = fileReviewReason(file, text);
    for (const finding of fileFindings) findings.push(completeFinding(file, finding, review?.(finding)));
  }
  // Another selected root may have safely read the same path. Keep read and parser skips when present.
  for (const file of unverifiedPaths) {
    recordFileSkip(
      skippedFiles,
      file,
      'Tracked file parent could not be verified inside the workspace. Check directory permissions and links.',
    );
  }
  findings.sort((first, second) => first.file.localeCompare(second.file) || first.line - second.line);
  return { scannedFiles, findings, ...(skippedFiles.size && { skippedFiles: [...skippedFiles.values()] }) };
}

export { hasInfrastructureFiles, isNamedConfigFile, kubernetesScanFilter, scanDockerfiles, scanProjectFiles, yamlFile };
