// Which files the file-based security checks read by name. It loads no checker code, so the language server can ask
// without loading the TypeScript compiler.
import path from 'node:path';
import { isEnvFileName } from './project-files.js';
import { isDockerfile } from './dockerfile.js';
import { isComposeFile } from './compose.js';
import { isGithubActionsFile } from './github-actions.js';
import { isCiPlatformFile } from './ci-platforms.js';
import { isWebServerConfig } from './nginx.js';
import { isTerraformFile } from './terraform.js';
import { isJenkinsfile } from './jenkinsfile.js';
import { relativePosix } from '../../shared/system/posix-path.js';

const yamlFile = /\.ya?ml$/i;
const hostingNames = new Set(['vercel.json', 'netlify.toml', '_headers', '_redirects']);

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

export { isHostingConfigFile, isNamedConfigFile, reportPath, yamlFile };
