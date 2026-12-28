// Which files the file-based security checks read by name. The checkers and the language server ask here, so asking
// loads no checker code.
import path from 'node:path';
import { normalizeSlashes, relativePosix } from './system/posix-path.js';

const yamlFile = /\.ya?ml$/i;
const hostingNames = new Set(['vercel.json', 'netlify.toml', '_headers', '_redirects']);

const dockerfileName = /^(?:.+\.)?Dockerfile(?:\..+)?$/i;
const languageSuffix = '(?:[cm]?[jt]sx?|py|rb|go|rs|java|kt|php|sh|ps1)';
// `Dockerfile.md` or `dockerfile.test.ts` is documentation or a test about a Dockerfile, and
// `Dockerfile.dockerignore` is its ignore file.
const nonDockerfileExtension = new RegExp(
  `\\.(?:md|mdx|txt|rst|adoc|html?|css|json|ya?ml|toml|ini|xml|dockerignore|(?:test|spec)\\.${languageSuffix})$`,
  'i',
);
const composeName = /^(?:docker-)?compose(?:[.-].+)?\.ya?ml$|\.compose\.ya?ml$/i;
const workflowPath = /(?:^|\/)\.github\/workflows\/[^/]+\.ya?ml$/i;
const actionMetadataName = /(?:^|\/)action\.ya?ml$/i;
const gitlabCiPath = /(?:^|\/)[^/]*\.gitlab-ci\.ya?ml$/i;
const azurePipelinesPath = /(?:^|\/)(?:azure-pipelines\.ya?ml|\.azure-pipelines\/[^/]+\.ya?ml)$/i;
const circleciPath = /(?:^|\/)\.circleci\/config\.ya?ml$/i;
const bitbucketPipelinesPath = /(?:^|\/)bitbucket-pipelines\.ya?ml$/i;
const webServerName = /(?:^|\/)(?:(?:nginx|httpd|apache2?)(?:\.[\w-]+)*\.conf(?:\.template)?|\.htaccess)$/i;
const webServerFolderFile =
  /(?:^|\/)(?:nginx|conf\.d|sites-(?:available|enabled)|apache2?|httpd)\/(?:[^/]+\/)*[^/]+\.conf(?:\.template)?$/i;
const terraformName = /\.tf$/i;
const jenkinsfileName = /^(?:Jenkinsfile(?:\..+)?|.+\.jenkinsfile)$/i;

function isEnvFileName(name: string) {
  return /^\.env(?:\..+)?$/i.test(name);
}

function isDockerfile(file: string) {
  const baseName = file.split('/').at(-1) ?? '';
  return dockerfileName.test(baseName) && !nonDockerfileExtension.test(baseName);
}

function isComposeFile(file: string) {
  return composeName.test(file.split('/').at(-1) ?? '');
}

function isGithubActionsFile(file: string): boolean {
  return workflowPath.test(normalizeSlashes(file)) || actionMetadataName.test(normalizeSlashes(file));
}

function isGitlabCiFile(file: string): boolean {
  return gitlabCiPath.test(normalizeSlashes(file));
}

function isAzurePipelinesFile(file: string): boolean {
  return azurePipelinesPath.test(normalizeSlashes(file));
}

function isCircleciFile(file: string): boolean {
  return circleciPath.test(normalizeSlashes(file));
}

function isBitbucketPipelinesFile(file: string): boolean {
  return bitbucketPipelinesPath.test(normalizeSlashes(file));
}

function isCiPlatformFile(file: string): boolean {
  return isGitlabCiFile(file) || isAzurePipelinesFile(file) || isCircleciFile(file) || isBitbucketPipelinesFile(file);
}

function isWebServerConfig(file: string): boolean {
  const normalized = normalizeSlashes(file);
  return webServerName.test(normalized) || webServerFolderFile.test(normalized);
}

function isTerraformFile(file: string): boolean {
  return terraformName.test(file.split(/[\\/]/).at(-1) ?? '');
}

function isJenkinsfile(file: string): boolean {
  return jenkinsfileName.test(file.split(/[\\/]/).at(-1) ?? '');
}

function isHostingConfigFile(file: string): boolean {
  return hostingNames.has(file.split(/[\\/]/).at(-1) ?? '');
}

function reportPath(absolute: string): string {
  return relativePosix(process.cwd(), absolute);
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

export {
  isAzurePipelinesFile,
  isBitbucketPipelinesFile,
  isCircleciFile,
  isCiPlatformFile,
  isComposeFile,
  isDockerfile,
  isEnvFileName,
  isGithubActionsFile,
  isGitlabCiFile,
  isHostingConfigFile,
  isJenkinsfile,
  isNamedConfigFile,
  isTerraformFile,
  isWebServerConfig,
  languageSuffix,
  reportPath,
  yamlFile,
};
