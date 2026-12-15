import assert from 'node:assert/strict';
import test from 'node:test';
import { checkAzurePipelines, isAzurePipelinesFile } from '../../lib/security/files/azure-pipelines.js';
import { assertLinearTime } from '../shared/linear-time.js';

const pipeline = 'azure-pipelines.yml';

function rules(text: string, file = pipeline) {
  return checkAzurePipelines(file, text).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('unknown Azure task names do not read inherited script inputs', () => {
  assert.deepEqual(rules('steps:\n  - task: constructor@1\n    inputs:\n      script: echo hello'), []);
});

test('Azure Pipelines paths are recognised by name', () => {
  for (const file of ['azure-pipelines.yml', 'build/azure-pipelines.yaml', '.azure-pipelines\\release.yml'])
    assert.ok(isAzurePipelinesFile(file), file);
  for (const file of ['pipelines.yml', 'azure-pipelines.json', '.azure-pipelines/templates/steps.yml'])
    assert.ok(!isAzurePipelinesFile(file), file);
  assert.deepEqual(rules('steps:\n  - script: echo $(Build.SourceVersionMessage)', 'ci.yml'), []);
});

test('branch names and commit messages pasted into scripts by a macro are reported', () => {
  const text = [
    'trigger: [main]',
    'steps:',
    '  - script: echo "$(Build.SourceVersionMessage)"',
    '  - bash: |',
    '      echo start',
    "      git tag 'v-$(build.sourcebranchname)'",
    '  - pwsh: Write-Host "$(System.PullRequest.SourceBranch)"',
    '  - task: Bash@3',
    '    inputs:',
    '      targetType: inline',
    '      script: echo $(Build.SourceBranch)',
    '  - task: AzureCLI@2',
    '    inputs:',
    '      inlineScript: az tag create --name "$(Build.SourceBranchName)"',
    "  - script: echo ${{ variables['Build.SourceBranchName'] }}",
    '  - script: echo "Built for $(Build.SourceVersionAuthor)"',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'azure-pipelines-script-injection:3',
    'azure-pipelines-script-injection:6',
    'azure-pipelines-script-injection:7',
    'azure-pipelines-script-injection:11',
    'azure-pipelines-script-injection:14',
    'azure-pipelines-script-injection:15',
    'azure-pipelines-script-injection:16',
  ]);
  const [first] = checkAzurePipelines(pipeline, text);
  assert.equal(first.column, 19);
  assert.match(first.message, /Build\.SourceVersionMessage/);
});

test('stages, jobs and deployment strategies are walked', () => {
  const text = [
    'stages:',
    '  - stage: Deploy',
    '    jobs:',
    '      - deployment: Web',
    '        strategy:',
    '          runOnce:',
    '            deploy:',
    '              steps:',
    '                - script: ./deploy.sh $(Build.SourceBranchName)',
  ].join('\n');
  assert.deepEqual(rules(text), ['azure-pipelines-script-injection:9']);
});

test('environment variables, trusted macros, other tasks and boolean expressions pass', () => {
  const text = [
    'variables:',
    '  script: $(Build.SourceBranchName)',
    'steps:',
    '  - script: echo "$BRANCH $(Build.BuildId) $(Build.SourceVersion)"',
    '    env:',
    '      BRANCH: $(Build.SourceBranchName)',
    '    displayName: Build $(Build.SourceBranchName)',
    '  - bash: echo "$BUILD_SOURCEVERSIONMESSAGE"',
    '  - task: PublishBuildArtifacts@1',
    '    inputs:',
    '      script: $(Build.SourceBranchName)',
    '  - task: Bash@3',
    '    inputs:',
    '      arguments: $(Build.SourceBranchName)',
    '      filePath: ./build.sh',
    "  - script: echo ${{ eq(variables['Build.SourceBranch'], 'refs/heads/main') }}",
    "  - script: echo ${{ variables['Build.SourceVersionMessage'] }}",
  ].join('\n');
  assert.deepEqual(rules(text), []);
});

test('a large adversarial script finishes quickly', () => {
  assertLinearTime((scale) =>
    checkAzurePipelines(
      pipeline,
      `steps:\n  - script: ${'${{'.repeat(100_000 * scale)}${'$(Build.SourceBranch'.repeat(20_000 * scale)}`,
    ),
  );
});
