// The CI/CD configuration checks beyond GitHub Actions: GitLab CI, Azure Pipelines, CircleCI and
// Bitbucket Pipelines. Each check reads only the files its platform loads by name.
import type { FileFinding } from '../types/file-finding.js';
import { checkAzurePipelines } from './azure-pipelines.js';
import { checkBitbucketPipelines } from './bitbucket-pipelines.js';
import { checkCircleci } from './circleci.js';
import { checkGitlabCi } from './gitlab-ci.js';
import { isCiPlatformFile } from '../../shared/config-file-names.js';

function checkCiPlatforms(file: string, text: string): FileFinding[] {
  return [
    ...checkGitlabCi(file, text),
    ...checkAzurePipelines(file, text),
    ...checkCircleci(file, text),
    ...checkBitbucketPipelines(file, text),
  ];
}

export { checkCiPlatforms, isCiPlatformFile };
