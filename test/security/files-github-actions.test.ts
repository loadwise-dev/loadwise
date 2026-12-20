import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { checkGithubActions, isGithubActionsFile } from '../../lib/security/files/github-actions.js';
import { hasInfrastructureFiles, scanProjectFiles } from '../../lib/security/files/index.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { tempProject } from '../shared/temp-project.js';

const workflow = '.github/workflows/ci.yml';
const pinnedCheckout = 'actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1';

function rules(text: string, file = workflow) {
  return checkGithubActions(file, text).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('workflow and action metadata paths are recognised', () => {
  for (const file of [
    '.github/workflows/ci.yml',
    'pkg\\.github\\workflows\\release.yaml',
    'action.yml',
    'a/b/action.yaml',
  ])
    assert.ok(isGithubActionsFile(file), file);
  for (const file of ['.github/dependabot.yml', 'workflows/ci.yml', '.github/workflows/notes.md'])
    assert.ok(!isGithubActionsFile(file), file);
  assert.deepEqual(rules('on: push\njobs:\n  a:\n    steps:\n      - run: echo ${{ github.head_ref }}', 'ci.yml'), []);
});

test('event text expanded into run and github-script is reported on its line', () => {
  const text = [
    'on: issues',
    'jobs:',
    '  triage:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    '      - run: |',
    '          echo "triaging"',
    '          echo "${{ github.event.issue.title }}" | ./label.sh',
    '      - uses: actions/github-script@ed597411d8f924073f98dfc5c65a23a2325f34cd',
    '        with:',
    '          script: |',
    '            const body = `${{ github.event.comment.body }}`;',
    '      - run: git switch "${{ github.head_ref }}" && echo "${{ github.event.pull_request.head.ref }}"',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'github-actions-script-injection:8',
    'github-actions-script-injection:12',
    'github-actions-script-injection:13',
    'github-actions-script-injection:13',
  ]);
  assert.match(checkGithubActions(workflow, text)[0].message, /github\.event\.issue\.title/);
});

test('event text passed through env, trusted contexts and non-script inputs pass', () => {
  const text = [
    'on: [issues, pull_request]',
    'jobs:',
    '  triage:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    '          HEAD: ${{ github.head_ref }}',
    '        run: |',
    '          echo "$TITLE" | ./label.sh',
    '          echo "${{ github.event.issue.number }} ${{ github.sha }} ${{ github.event.pull_request.head.sha }}"',
    '      - uses: actions/github-script@ed597411d8f924073f98dfc5c65a23a2325f34cd',
    '        with:',
    '          title: ${{ github.event.issue.title }}',
    '          script: console.log(context.payload.issue.title)',
  ].join('\n');
  assert.deepEqual(rules(text), []);
});

test('composite action steps are checked for script injection', () => {
  const text = [
    'name: Comment',
    'runs:',
    '  using: composite',
    '  steps:',
    '    - shell: bash',
    '      run: echo "${{ github.event.pull_request.title }}"',
  ].join('\n');
  assert.deepEqual(rules(text, '.github/actions/comment/action.yml'), ['github-actions-script-injection:6']);
});

test('pull_request_target and workflow_run workflows that check out the pull request code are reported', () => {
  const target = [
    'on:',
    '  pull_request_target:',
    '    types: [opened, synchronize]',
    'permissions:',
    '  contents: read',
    'jobs:',
    '  build:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    `      - uses: ${pinnedCheckout}`,
    '        with:',
    '          ref: ${{ github.event.pull_request.head.sha }}',
    '      - run: npm ci && npm test',
  ].join('\n');
  assert.deepEqual(rules(target), ['github-actions-pull-request-target-checkout:12']);
  const fork = target.replace(
    'ref: ${{ github.event.pull_request.head.sha }}',
    'repository: ${{ github.event.pull_request.head.repo.full_name }}\n          ref: ${{ github.head_ref }}',
  );
  assert.deepEqual(rules(fork), ['github-actions-pull-request-target-checkout:12']);
  for (const input of [
    'repository: ${{ github.event.pull_request.head.repo.full_name }}',
    'ref: ${{ github.event.pull_request.merge_commit_sha }}',
    'ref: pull/${{ github.event.number }}/head',
    'ref: ${{ GitHub.Event.Pull_Request.Head.SHA }}',
    "ref: ${{ github.event.pull_request.head['sha'] }}",
    'repository: ${{ github.event.pull_request.head.repo.owner.login }}/app',
  ]) {
    const variant = target.replace('ref: ${{ github.event.pull_request.head.sha }}', input);
    assert.deepEqual(rules(variant), ['github-actions-pull-request-target-checkout:12'], input);
  }
  const run = [
    'on:',
    '  workflow_run:',
    '    workflows: [CI]',
    '    types: [completed]',
    'jobs:',
    '  report:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    `      - uses: ${pinnedCheckout}`,
    '        with: { ref: "${{ github.event.workflow_run.head_sha }}" }',
  ].join('\n');
  assert.deepEqual(rules(run), ['github-actions-pull-request-target-checkout:10']);
});

test('a job or step if: that limits the checkout to trusted code makes it contextual unless ORed', () => {
  const guarded = (jobCondition: string, stepCondition = '') =>
    [
      'on: [pull_request_target, push, workflow_run]',
      'jobs:',
      '  build:',
      ...(jobCondition ? [`    if: ${jobCondition}`] : []),
      '    runs-on: ubuntu-latest',
      '    steps:',
      `      - uses: ${pinnedCheckout}`,
      ...(stepCondition ? [`        if: ${stepCondition}`] : []),
      '        with:',
      '          ref: ${{ github.event.pull_request.head.sha }}',
    ].join('\n');
  const contextual = (text: string) =>
    checkGithubActions(workflow, text).map(({ contextualReason }) => (contextualReason ? 'contextual' : 'normal'));
  for (const condition of [
    'github.event.pull_request.head.repo.full_name == github.repository',
    '${{ github.repository == github.event.pull_request.head.repo.full_name }}',
    'github.event.pull_request.head.repo.fork == false',
    "${{ !github.event.pull_request.head.repo.fork && github.actor != 'dependabot[bot]' }}",
    "github.event.workflow_run.event == 'push'",
    "github.event_name == 'push'",
    "${{ (github.event_name == 'push') && always() }}",
  ]) {
    assert.deepEqual(contextual(guarded(condition)), ['contextual'], condition);
    assert.deepEqual(contextual(guarded('', condition)), ['contextual'], condition);
  }
  for (const condition of [
    "github.event.pull_request.head.repo.full_name == github.repository || github.event_name == 'pull_request_target'",
    "github.event_name == 'pull_request_target'",
    'github.repository_owner == github.event.pull_request.head.repo.owner.login',
    '${{ !(github.event.pull_request.head.repo.full_name == github.repository) }}',
    '${{ !github.event.pull_request.head.repo.fork == false }}',
    "${{ contains('github.event.pull_request.head.repo.fork == false', 'fork') }}",
    "${{ contains('false', github.event.pull_request.head.repo.full_name == github.repository) }}",
    '${{ (github.event.pull_request.head.repo.fork == false) == false }}',
    '${{ github.event.pull_request.head.repo.fork == false == false }}',
    "${{ contains(')', github.event.pull_request.head.repo.fork == false) }}",
    '${{ false == (github.event.pull_request.head.repo.fork == false) }}',
    '${{ false == github.event.pull_request.head.repo.fork == false }}',
    '${{ true != (github.event.pull_request.head.repo.full_name == github.repository) }}',
  ]) {
    assert.deepEqual(contextual(guarded(condition)), ['normal'], condition);
  }
});

test('a checkout of an env variable set to the pull request code is reported at the input', () => {
  const checkout = (stepEnv: string[], jobEnv: string[] = [], trigger = 'pull_request_target') =>
    [
      `on: ${trigger}`,
      'jobs:',
      '  build:',
      ...jobEnv,
      '    runs-on: ubuntu-latest',
      '    steps:',
      `      - uses: ${pinnedCheckout}`,
      ...stepEnv,
      '        with:',
      '          ref: ${{ env.PR_REF }}',
    ].join('\n');
  const stepEnv = ['        env:', '          PR_REF: ${{ github.event.pull_request.head.sha }}'];
  assert.deepEqual(rules(checkout(stepEnv)), ['github-actions-pull-request-target-checkout:10']);
  const jobEnv = ['    env:', '      PR_REF: ${{ github.event.pull_request.head.sha }}'];
  assert.deepEqual(rules(checkout([], jobEnv)), ['github-actions-pull-request-target-checkout:10']);
  // A step env can build on the job env it inherits.
  const chained = ['        env:', '          PR_REF: refs/heads/${{ env.PR_REF }}'];
  assert.deepEqual(rules(checkout(chained, jobEnv)), ['github-actions-pull-request-target-checkout:12']);
  const shadowed = ['        env:', '          PR_REF: ${{ github.base_ref }}'];
  assert.deepEqual(rules(checkout(shadowed, jobEnv)), []);
  assert.deepEqual(rules(checkout(stepEnv, [], 'pull_request')), []);
});

test('the same checkout under pull_request, or of the base ref under pull_request_target, passes', () => {
  const steps = [
    'jobs:',
    '  build:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    `      - uses: ${pinnedCheckout}`,
    '        with:',
    '          ref: ${{ github.event.pull_request.head.sha }}',
  ];
  assert.deepEqual(rules(['on: pull_request', ...steps].join('\n')), []);
  const base = ['on: pull_request_target', ...steps.slice(0, 6), '          ref: ${{ github.base_ref }}'];
  assert.deepEqual(rules(base.join('\n')), []);
  assert.deepEqual(rules(['on: pull_request_target', ...steps.slice(0, 5)].join('\n')), []);
});

// `rule:line` for normal findings, `rule:line:contextual` for contextual ones.
function unpinned(text: string, file = workflow) {
  return checkGithubActions(file, text)
    .filter(({ ruleId }) => ruleId === 'github-actions-unpinned-action')
    .map(({ line, contextualReason }) => `${line}${contextualReason ? ':contextual' : ''}`);
}

function stepUses(...refs: string[]) {
  return ['on: push', 'jobs:', '  build:', '    runs-on: ubuntu-latest', '    steps:', ...refs].join('\n');
}

test('third-party actions on a tag or branch, and any action on a branch, are normal findings', () => {
  const text = [
    'on: push',
    'jobs:',
    '  release:',
    '    uses: octo-org/shared/.github/workflows/release.yml@main',
    '  build:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    '      - uses: pnpm/action-setup@v4',
    '      - uses: "softprops/action-gh-release@v2.0.8"',
    "      - uses: 'styfle/cancel-workflow-action@0.11.0' # v0.11.0",
    '      - uses: calibreapp/image-actions@main',
    '      - uses: actions/checkout@main',
    '      - uses: github/codeql-action/init@master',
    '      - uses: tj-actions/changed-files@a1b2c3d',
    '      - uses: docker://alpine:3.20',
    '      - uses: docker://rhysd/actionlint:latest',
  ].join('\n');
  assert.deepEqual(unpinned(text), ['4', '8', '9', '10', '11', '12', '13', '14', '15', '16']);
  const findings = checkGithubActions(workflow, text);
  assert.match(findings[1].message, /Third-party action "pnpm\/action-setup@v4".*tag "v4".*commit SHA/);
  assert.match(findings[5].message, /GitHub-owned action "actions\/checkout@main".*branch "main"/);
  assert.match(findings[8].message, /Docker image "docker:\/\/alpine:3\.20".*image digest/);
});

test('GitHub-owned actions on a release tag are contextual', () => {
  const text = stepUses(
    '      - uses: actions/checkout@v4',
    '      - uses: actions/setup-node@v4.1.0',
    '      - uses: github/codeql-action/upload-sarif@v3',
    '      - uses: Actions/Cache@v4',
  );
  assert.deepEqual(unpinned(text), ['6:contextual', '7:contextual', '8:contextual', '9:contextual']);
  assert.match(checkGithubActions(workflow, text)[0].contextualReason ?? '', /GitHub-owned action on a release tag/);
});

test('the SLSA generator reusable workflow on its release tag is contextual', () => {
  const text = [
    'on: push',
    'jobs:',
    '  provenance:',
    '    uses: slsa-framework/slsa-github-generator/.github/workflows/generator_container_slsa3.yml@v2.1.0',
    '  other:',
    '    uses: slsa-framework/slsa-github-generator/.github/workflows/generator_container_slsa3.yml@main',
  ].join('\n');
  assert.deepEqual(unpinned(text), ['4:contextual', '6']);
});

test('SHA pins, local actions and workflows, digest-pinned images and expressions are not reported', () => {
  const sha = '23f22cd43608bae7a1f1fa2603d7314dee9538a5';
  const text = [
    'on: push',
    'jobs:',
    '  reuse:',
    '    uses: ./.github/workflows/test-e2e-reusable.yml',
    '  shared:',
    `    uses: octo-org/shared/.github/workflows/release.yml@${sha}`,
    '  build:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    `      - uses: ossf/scorecard-action@${sha} # v2.6.0`,
    `      - uses: "pnpm/action-setup@${sha}" #v4`,
    `      - uses: actions/checkout@${sha.toUpperCase()}`,
    '      - uses: ./.github/actions/setup',
    `      - uses: docker://alpine@sha256:${'a'.repeat(64)}`,
    `      - uses: docker://ghcr.io/owner/image:1.2@sha256:${'0f'.repeat(32)}`,
    '      - uses: ${{ matrix.action }}',
    '      - uses: octo-org/action@${{ inputs.ref }}',
    '      - uses: octo-org/action',
    '      - name: no uses',
    '        run: echo octo-org/action@v1',
  ].join('\n');
  assert.deepEqual(unpinned(text), []);
});

test('composite action metadata reports its own step uses', () => {
  const text = [
    'name: setup',
    'runs:',
    '  using: composite',
    '  steps:',
    '    - uses: pnpm/action-setup@v4',
    '    - uses: actions/setup-node@v4',
    `    - uses: ${pinnedCheckout} # v7.0.1`,
    '    - uses: ./.github/actions/cache',
  ].join('\n');
  assert.deepEqual(unpinned(text, '.github/actions/setup/action.yml'), ['5', '6:contextual']);
});

function runStep(...lines: string[]) {
  return ['on: issues', 'jobs:', '  triage:', '    runs-on: ubuntu-latest', '    steps:', ...lines].join('\n');
}

test('an unterminated expression does not make the scan quadratic', () => {
  assertLinearTime((scale) => {
    const script = Array.from({ length: 20_000 * scale }, () => '          echo ${{ github.sha } }').join('\n');
    assert.deepEqual(rules(runStep('      - run: |', script)), []);
  });
});

test('many boolean uses of event text in one expression do not make the scan quadratic', () => {
  assertLinearTime((scale) => {
    const checks = Array.from({ length: 20_000 * scale }, () => "contains(github.event.issue.title, 'x')").join(' && ');
    assert.deepEqual(rules(runStep(`      - run: echo \${{ ${checks} }}`)), []);
  });
});

test('many unclosed index brackets before event text do not make the scan quadratic', () => {
  const pageNameRun = (scale: number) =>
    runStep(
      `      - run: echo \${{ ${'github.event.pages['.repeat(20_000 * scale)} github.event.pages[0].page_name }}`,
    );
  for (const scale of [1, 2]) assert.deepEqual(rules(pageNameRun(scale)), ['github-actions-script-injection:6']);
  assertLinearTime((scale) => assert.deepEqual(rules(pageNameRun(scale)), ['github-actions-script-injection:6']));
});

test('untrusted text that only feeds a comparison or contains/startsWith/endsWith passes', () => {
  const safe = runStep(
    "      - run: echo ${{ contains(github.event.issue.title, 'bug') }} ${{ github.event.issue.title == 'x' }}",
    "      - run: echo ${{ startsWith(github.head_ref, 'fix/') }} ${{ 'x' != github.event.comment.body }}",
    "      - run: echo ${{ endsWith(github.event.issue['body'], '?') && 'yes' || 'no' }}",
  );
  assert.deepEqual(rules(safe), []);
  // A longer property name is another, empty context, not the branch name.
  assert.deepEqual(
    rules(runStep('      - run: echo ${{ github.head_ref_name }} ${{ github.event.issue.title-x }}')),
    [],
  );
  const unsafe = runStep(
    "      - run: echo ${{ github.event.issue.title == 'x' && 'a' || github.event.issue.body }}",
    "      - run: echo ${{ contains(github.event.issue.title, 'bug') && github.event.issue.title }}",
  );
  assert.deepEqual(rules(unsafe), ['github-actions-script-injection:6', 'github-actions-script-injection:7']);
});

test('case-insensitive, bracketed and serialized event text is reported', () => {
  const text = runStep(
    '      - run: echo "${{ GitHub.Event.Issue.Title }}"',
    `      - run: echo "\${{ github.event.issue['title'] }}" "\${{ github['head_ref'] }}"`,
    "      - run: echo '${{ toJSON(github.event) }}' '${{ toJson(github.event.issue) }}'",
    `      - run: echo '\${{ toJSON(github.event.issue.number) }}' "\${{ 'github.head_ref' }}"`,
  );
  assert.deepEqual(rules(text), [
    'github-actions-script-injection:6',
    'github-actions-script-injection:7',
    'github-actions-script-injection:7',
    'github-actions-script-injection:8',
    'github-actions-script-injection:8',
  ]);
  const forkRepository = runStep(
    '      - run: echo "${{ github.event.pull_request.head.repo.description }}"',
    "      - run: echo '${{ toJSON(github.event.pull_request.head.repo) }}'",
    '      - run: echo "${{ github.event.pull_request.head.repo.name }}"',
    '      - run: echo "${{ github.event.workflow_run.head_repository.description }}"',
    '      - run: echo "${{ github.event.workflow_run.head_repository.default_branch }}"',
    '      - run: echo "${{ github.event.head_commit.committer.name }} ${{ github.event.commits[0].committer.email }}"',
    "      - run: echo '${{ toJSON(github.event.commits[0]) }}'",
    "      - run: echo '${{ toJSON(github.event.workflow_run.head_commit) }}'",
  );
  assert.deepEqual(rules(forkRepository), [
    'github-actions-script-injection:6',
    'github-actions-script-injection:7',
    'github-actions-script-injection:9',
    'github-actions-script-injection:10',
    'github-actions-script-injection:11',
    'github-actions-script-injection:11',
    'github-actions-script-injection:12',
    'github-actions-script-injection:13',
  ]);
});

test('a script reached through a YAML alias and case-variant input names are checked', () => {
  const aliased = [
    'on: issues',
    'env:',
    '  GREETING: &greeting echo "${{ github.event.issue.title }}"',
    'jobs:',
    '  triage:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    '      - run: *greeting',
  ].join('\n');
  assert.deepEqual(rules(aliased), ['github-actions-script-injection:8']);
  const githubScript = runStep(
    '      - uses: actions/github-script@60a0d83039c74a4aee543508d2ffcb1c3799cdea',
    '        with:',
    '          Script: console.log("${{ github.event.issue.title }}")',
  );
  assert.deepEqual(rules(githubScript), ['github-actions-script-injection:8']);
  const checkout = [
    'on: pull_request_target',
    'jobs:',
    '  build:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    `      - uses: ${pinnedCheckout}`,
    '        with:',
    '          Ref: ${{ github.event.pull_request.head.sha }}',
  ].join('\n');
  assert.deepEqual(rules(checkout), ['github-actions-pull-request-target-checkout:8']);
  const aliasedTrigger = [
    'env:',
    '  TRIGGER: &trigger pull_request_target',
    'on: *trigger',
    ...checkout.split('\n').slice(1),
  ];
  assert.deepEqual(rules(aliasedTrigger.join('\n')), ['github-actions-pull-request-target-checkout:10']);
});

test('aliased uses values and checkout inputs are checked and reported at the alias', () => {
  const text = [
    'on: pull_request_target',
    'env:',
    '  ACTION: &action someone/deploy@main',
    '  CHECKOUT: &checkout actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1',
    '  HEAD: &head ${{ github.event.pull_request.head.sha }}',
    'jobs:',
    '  build:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    '      - uses: *action',
    '      - uses: *checkout',
    '        with:',
    '          ref: *head',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'github-actions-unpinned-action:10',
    'github-actions-pull-request-target-checkout:13',
  ]);
  const aliasedInputs = [
    'on: pull_request_target',
    'jobs:',
    '  build:',
    '    runs-on: ubuntu-latest',
    '    steps:',
    `      - uses: ${pinnedCheckout}`,
    '        with: &inputs',
    '          ref: ${{ github.event.pull_request.head.sha }}',
    `      - uses: ${pinnedCheckout}`,
    '        with: *inputs',
  ].join('\n');
  assert.deepEqual(rules(aliasedInputs), [
    'github-actions-pull-request-target-checkout:8',
    'github-actions-pull-request-target-checkout:10',
  ]);
});

test('a checkout of a literal pull request ref under pull_request_target is reported', () => {
  const checkout = (ref: string) =>
    [
      'on: pull_request_target',
      'jobs:',
      '  build:',
      '    runs-on: ubuntu-latest',
      '    steps:',
      `      - uses: ${pinnedCheckout}`,
      '        with:',
      `          ref: ${ref}`,
    ].join('\n');
  assert.deepEqual(rules(checkout('pull/123/head')), ['github-actions-pull-request-target-checkout:8']);
  assert.deepEqual(rules(checkout('pull/123/merge')), ['github-actions-pull-request-target-checkout:8']);
  assert.deepEqual(rules(checkout('feature/pull/123/head-start')), []);
  assert.deepEqual(rules(checkout('feature-pull/123/head-feature')), []);
});

test("a quoted '}}' inside an expression does not end it", () => {
  const text = runStep(
    '      - run: echo "${{ contains(github.event.issue.title, \'}}\') && github.event.issue.body }}"',
    '      - run: echo "${{ format(\'{0}}}\', github.sha) }}"',
    "      - run: echo \"${{ format('it''s }}', github.event.issue.body) }}\"",
  );
  assert.deepEqual(rules(text), ['github-actions-script-injection:6', 'github-actions-script-injection:8']);
});

test('many unterminated string literals in expressions do not make the scan quadratic', () => {
  assertLinearTime((scale) => {
    const script = Array.from({ length: 20_000 * scale }, () => "          echo ${{ 'x").join('\n');
    assert.deepEqual(rules(runStep('      - run: |', script)), []);
  });
  assertLinearTime((scale) => {
    assert.deepEqual(rules(runStep(`      - run: echo "\${{{{${"''".repeat(20_000 * scale)}"`)), []);
  }, 'repeated quotes');
});

test('env values set from event text are reported when the script expands them', () => {
  const text = [
    'on: issues',
    'env:',
    '  TITLE: "Issue: ${{ github.event.issue.title }}"',
    '  SHADOW: ${{ github.event.issue.body }}',
    'jobs:',
    '  triage:',
    '    runs-on: ubuntu-latest',
    '    env:',
    '      BODY: ${{ github.event.comment.body }}',
    "      LABEL: ${{ contains(github.event.issue.title, 'bug') }}",
    '    steps:',
    '      - env:',
    '          SHADOW: fixed',
    '          COPY: ${{ env.BODY }}',
    '        run: echo "${{ env.TITLE }}" "${{ env.SHADOW }}" "${{ env.LABEL }}" "${{ env.COPY }}"',
    '      - run: echo "${{ env.shadow }}" "$TITLE"',
  ].join('\n');
  const findings = checkGithubActions(workflow, text);
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => `${ruleId}:${line}:${column}`),
    [
      'github-actions-script-injection:15:20',
      'github-actions-script-injection:15:78',
      'github-actions-script-injection:16:20',
    ],
  );
  assert.match(findings[0].message, /env\.TITLE.*set from `github\.event\.issue\.title`/);
  assert.match(findings[1].message, /env\.COPY.*set from `github\.event\.comment\.body`/);
});

test('long command assignments and aliased run scripts retain the evaluated environment', () => {
  const assignments = 'MODE=' + 'a'.repeat(70);
  const text = runStep(
    '      - run: &script eval "$TITLE"',
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    '        run: *script',
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    '        run: |',
    '          ' + assignments + ' sh -c "$TITLE"',
    '          ' + assignments + ' echo "$TITLE"',
    '      - uses: DOCKER://alpine:latest',
  );
  assert.deepEqual(rules(text), [
    'github-actions-script-injection:9',
    'github-actions-script-injection:13',
    'github-actions-unpinned-action:15',
  ]);
});

test('an env value set from event text and evaluated by eval or sh -c is reported', () => {
  const text = runStep(
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    '          SAFE: ${{ github.event.issue.number }}',
    '        run: |',
    '          echo "$TITLE"',
    '          eval "$TITLE"',
    '          bash -c "${TITLE}"',
    '          eval "$SAFE"',
  );
  assert.deepEqual(rules(text), ['github-actions-script-injection:11', 'github-actions-script-injection:12']);
  const nested = runStep(
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    '        run: |',
    '          eval "echo $TITLE"',
    '          ash -c \'echo hi\'; ash -c "$TITLE"',
    '          eval $TITLE',
    '          eval echo "$TITLE"',
    '          eval -- "$TITLE"',
    `          eval "$(printf '%s' "$TITLE")"`,
    '          if true; then eval "$TITLE"; fi',
  );
  assert.deepEqual(rules(nested), [
    'github-actions-script-injection:9',
    'github-actions-script-injection:10',
    'github-actions-script-injection:11',
    'github-actions-script-injection:12',
    'github-actions-script-injection:13',
    'github-actions-script-injection:14',
    'github-actions-script-injection:15',
  ]);
});

test('eval of event text that is only printed, commented out or single-quoted data passes', () => {
  const text = runStep(
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    '        run: |',
    `          echo 'eval "$TITLE"'`,
    '          echo "run eval $TITLE later"',
    '          # eval "$TITLE"',
    "          sh -c 'echo $TITLE'",
    '          echo eval "$TITLE"',
    `          echo 'x; eval "$TITLE"'`,
    `          echo "x; eval $TITLE"`,
  );
  assert.deepEqual(rules(text), []);
});

test('deeply nested parentheses or many guards in an if: do not make the scan quadratic', () => {
  const guard = 'github.event.pull_request.head.repo.fork == false';
  const checkout = (condition: string) =>
    [
      'on: pull_request_target',
      'jobs:',
      '  build:',
      `    if: \${{ ${condition} }}`,
      '    runs-on: ubuntu-latest',
      '    steps:',
      `      - uses: ${pinnedCheckout}`,
      '        with:',
      '          ref: ${{ github.event.pull_request.head.sha }}',
    ].join('\n');
  assertLinearTime((scale) => {
    const depth = 20_000 * scale;
    assert.equal(rules(checkout(`${'('.repeat(depth)}${guard}${') == true'.repeat(depth)}`)).length, 1);
  }, 'nested parentheses');
  assertLinearTime((scale) => {
    const guards = Array.from({ length: 5_000 * scale }, () => `contains('x', ${guard})`).join(' && ');
    assert.equal(rules(checkout(guards)).length, 1);
  }, 'many guards');
});

test('many comments and quoted strings in a script do not make the eval scan quadratic', () => {
  assertLinearTime((scale) => {
    const script = Array.from({ length: 20_000 * scale }, () => `          echo 'a' "b" # c`).join('\n');
    assert.deepEqual(
      rules(runStep('      - env:', '          T: ${{ github.event.issue.title }}', '        run: |', script)),
      [],
    );
  });
});

test('keyword runs, unterminated quotes and assignment chains do not make the eval scan quadratic', () => {
  for (const [label, prefix, unit] of [
    ['keywords', '', 'do-'],
    ['keyword paths', '', 'if/'],
    ['escaped quotes', '"', '\\"'],
    ['assignment chains', '', '(A=x'],
  ]) {
    assertLinearTime((scale) => {
      rules(runStep('      - run: |', `          ${prefix}${unit.repeat(20_000 * scale)}`));
    }, label);
  }
});

function taintedScript(...lines: string[]) {
  return runStep(
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    '        run: |',
    ...lines.map((line) => `          ${line}`),
  );
}

test('eval in a group, a case arm, after assignments, across a continuation or deeply indented is reported', () => {
  const text = taintedScript(
    '{ eval "$TITLE"; }',
    'case x in a) eval "$TITLE" ;; esac',
    'MODE=1 eval "$TITLE"',
    'eval \\',
    '  "$TITLE"',
    `${' '.repeat(40)}eval "$TITLE"`,
    'bash -lc "$TITLE"',
    'bash -ec "echo $TITLE"',
    'zsh -c "$TITLE"',
    'echo "a \\',
    '  b"',
    'eval "$TITLE"',
  );
  assert.deepEqual(
    rules(text),
    [9, 10, 11, 12, 14, 15, 16, 17, 20].map((line) => `github-actions-script-injection:${line}`),
  );
});

test('eval of an escaped, differently cased, printed or other-context variable passes', () => {
  const text = taintedScript(
    'eval "echo \\$TITLE"',
    'bash -c "echo \\$TITLE"',
    'title=safe; eval "$title"',
    `echo \${#TITLE}; echo '; eval "$TITLE"'`,
    'echo "usage: \\',
    '  eval $TITLE"',
    'echo "${{ matrix.env.TITLE }} ${{ steps.x.outputs.env.TITLE }}"',
  );
  assert.deepEqual(rules(text), []);
  assert.deepEqual(rules(taintedScript('eval "echo \\\\$TITLE"')), ['github-actions-script-injection:9']);
});

test('a quoted one-line run: is decoded before the eval check', () => {
  const step = (run: string) => [
    '      - env:',
    '          TITLE: ${{ github.event.issue.title }}',
    `        run: ${run}`,
  ];
  const text = runStep(...step('"eval $TITLE"'), ...step(`'eval "$TITLE"'`), ...step(`"echo 'eval $TITLE'"`));
  assert.deepEqual(rules(text), ['github-actions-script-injection:8', 'github-actions-script-injection:11']);
});

test('an eval finding is reported at the evaluating command', () => {
  const [finding] = checkGithubActions(workflow, taintedScript(`ash -c 'echo hi'; ash -c "$TITLE"`));
  assert.deepEqual([finding.line, finding.column], [9, 29]);
});

test('a duplicate key does not hide the findings of the rest of the workflow', () => {
  const text = runStep('      - name: one', '        name: two', '        run: echo "${{ github.event.issue.title }}"');
  assert.deepEqual(rules(text), ['github-actions-script-injection:8']);
});

test('invalid YAML and non-map documents produce no findings', () => {
  assert.deepEqual(rules('on: push\njobs: [\n'), []);
  assert.deepEqual(rules('- just\n- a list\n'), []);
});

test('the project scan reads workflow files and reports them with YAML examples', (context) => {
  const root = tempProject(context, {
    '.github/workflows/ci.yml':
      'on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: pnpm/action-setup@v4\n',
  });
  assert.equal(hasInfrastructureFiles(root), true);
  const result = scanProjectFiles([root]);
  const finding = result.findings.find(({ ruleId }) => ruleId === 'github-actions-unpinned-action');
  assert.equal(finding?.line, 6);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'yaml');
});

test('nested workflows, lock-verified refs and same-owner actions are contextual; other refs still report', (context) => {
  const steps = (...uses: string[]) =>
    `on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n${uses.map((use) => `      - uses: ${use}\n`).join('')}`;
  const root = tempProject(context, {
    '.git/config': '[core]\n\tbare = false\n[remote "origin"]\n\turl = git@github.com:Changesets/changesets.git\n',
    '.github/workflows/actions.lock': [
      'version: v0.0.3',
      'dependencies:',
      "  'codecov/codecov-action@v7.1.1':",
      "    ref: 'v7.1.1'",
      "    commit: 'sha1-303a32d7a59b442fa8d48b6a1cc6825c09c847a5'",
      "  'pnpm/action-setup@v4':",
      "    ref: 'v4'",
      '',
    ].join('\n'),
    '.github/workflows/ci.yml': steps(
      'codecov/codecov-action@v7.1.1',
      'codecov/codecov-action@v7.1.0',
      'pnpm/action-setup@v4',
      'changesets/action@v1',
    ),
    'packages/lib/.github/workflows/publish.yml': steps('pnpm/action-setup@v4'),
    'packages/lib/action.yml': 'runs:\n  using: composite\n  steps:\n    - uses: pnpm/action-setup@v4\n',
  });
  const findings = scanProjectFiles([root]).findings.filter(
    ({ ruleId }) => ruleId === 'github-actions-unpinned-action',
  );
  // Every step still reports; a reason only moves a finding out of the default output.
  assert.equal(findings.length, 6);
  const reasonAt = (file: string, line: number) => {
    const matching = findings.filter((finding) => finding.file?.endsWith(file) && finding.line === line);
    assert.equal(matching.length, 1, `${file}:${line}`);
    return matching[0].contextualReason;
  };
  const ci = '.github/workflows/ci.yml';
  assert.match(reasonAt(ci, 6) ?? '', /actions\.lock/);
  // A different tag of a locked action, and a lock entry without a commit, are not pinned.
  assert.equal(reasonAt(ci, 7), undefined);
  assert.equal(reasonAt(ci, 8), undefined);
  assert.match(reasonAt(ci, 9) ?? '', /repository's own owner/);
  assert.match(reasonAt('packages/lib/.github/workflows/publish.yml', 6) ?? '', /never executes/);
  // A composite action runs wherever a workflow calls it, so it stays in scope.
  assert.equal(reasonAt('packages/lib/action.yml', 4), undefined);
});

test('without a github.com origin, an action of the same name still reports', (context) => {
  const root = tempProject(context, {
    '.git/config': '[remote "origin"]\n\turl = https://gitlab.com/changesets/changesets.git\n',
    '.github/workflows/ci.yml':
      'on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: changesets/action@v1\n',
  });
  const findings = unpinnedFindings(root);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
});

function unpinnedFindings(root: string) {
  return scanProjectFiles([root]).findings.filter(({ ruleId }) => ruleId === 'github-actions-unpinned-action');
}

const workflowSteps = (...uses: string[]) =>
  `on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n${uses.map((use) => `      - uses: ${use}\n`).join('')}`;
const lockedCommitId = 'sha1-' + '303a32d7a59b442fa8d48b6a1cc6825c09c847a5';
const lockEntry = (key: string, ref: string, commit = lockedCommitId) =>
  [`  '${key}':`, `    ref: '${ref}'`, `    commit: '${commit}'`].join('\n');
const lockDocument = (...entries: string[]) => ['version: v0.0.3', 'dependencies:', ...entries, ''].join('\n');
const gitConfig = (url: string) => `[remote "origin"]\n\turl = ${url}\n`;

test('a remote on a host that only ends in github.com gives no owner', (context) => {
  for (const url of ['https://notgithub.com/changesets/changesets.git', 'git@github.com.evil.test:changesets/x.git']) {
    const root = tempProject(context, {
      '.git/config': gitConfig(url),
      '.github/workflows/ci.yml': workflowSteps('changesets/action@v1'),
    });
    const findings = unpinnedFindings(root);
    assert.equal(findings.length, 1, url);
    assert.equal(findings[0].contextualReason, undefined, url);
  }
  for (const url of ['https://github.com/changesets/changesets.git', 'ssh://git@github.com/changesets/changesets']) {
    const root = tempProject(context, {
      '.git/config': gitConfig(url),
      '.github/workflows/ci.yml': workflowSteps('changesets/action@v1'),
    });
    assert.match(unpinnedFindings(root)[0]?.contextualReason ?? '', /repository's own owner/, url);
  }
});

test("the owner's own action or reusable workflow on a branch is a normal finding", (context) => {
  const root = tempProject(context, {
    '.git/config': '[core]\n\tbare = false\n[remote "origin"]\n\turl = git@github.com:changesets/changesets.git\n',
    '.github/workflows/ci.yml': [
      'on: pull_request',
      'jobs:',
      '  title:',
      '    uses: changesets/devtools/.github/workflows/title.yml@main',
      '  test:',
      '    runs-on: ubuntu-latest',
      '    steps:',
      '      - uses: changesets/action@master',
      '      - uses: changesets/action@v1',
      '',
    ].join('\n'),
  });
  const findings = scanProjectFiles([root]).findings.filter(
    ({ ruleId }) => ruleId === 'github-actions-unpinned-action',
  );
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, contextualReason ? 'C' : 'D']),
    [
      [4, 'D'],
      [8, 'D'],
      [9, 'C'],
    ],
  );
});

test('a lock file pins only a well-formed entry of a valid document', (context) => {
  const cases = {
    duplicateKey: lockDocument(lockEntry('pnpm/action-setup@v4', 'v4'), "  'pnpm/action-setup@v4':\n    ref: 'v4'"),
    mismatchedRef: lockDocument(lockEntry('pnpm/action-setup@v4', 'v5')),
    unknownDigest: lockDocument(lockEntry('pnpm/action-setup@v4', 'v4', 'sha7-' + 'a'.repeat(41))),
    shortDigest: lockDocument(lockEntry('pnpm/action-setup@v4', 'v4', 'sha256-' + 'a'.repeat(40))),
  };
  for (const [name, lock] of Object.entries(cases)) {
    const root = tempProject(context, {
      '.git/config': gitConfig('https://gitlab.com/example/project.git'),
      '.github/workflows/actions.lock': lock,
      '.github/workflows/ci.yml': workflowSteps('pnpm/action-setup@v4'),
    });
    const findings = unpinnedFindings(root);
    assert.equal(findings.length, 1, name);
    assert.equal(findings[0].contextualReason, undefined, name);
  }
});

test('lock evidence is read per scan and only from a file the scan may read', (context) => {
  const root = tempProject(context, {
    '.git/config': gitConfig('https://gitlab.com/example/project.git'),
    '.github/workflows/actions.lock': lockDocument(lockEntry('pnpm/action-setup@v4', 'v4')),
    '.github/workflows/ci.yml': workflowSteps('pnpm/action-setup@v4'),
  });
  assert.match(unpinnedFindings(root)[0]?.contextualReason ?? '', /actions\.lock/);
  fs.rmSync(path.join(root, '.github/workflows/actions.lock'));
  const findings = unpinnedFindings(root);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
});

test('an untracked lock file does not pin the actions of a tracked workflow', (context) => {
  const root = tempProject(context, {
    '.github/workflows/actions.lock': lockDocument(lockEntry('pnpm/action-setup@v4', 'v4')),
    '.github/workflows/ci.yml': workflowSteps('pnpm/action-setup@v4'),
  });
  git(root, 'init', '-q');
  git(root, 'add', '.github/workflows/ci.yml');
  const findings = unpinnedFindings(root);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
});

test('outside a repository a workflow is not assumed never to run, whatever the working directory', (context) => {
  const workspace = tempProject(context, {
    'app/.github/workflows/ci.yml': workflowSteps('pnpm/action-setup@v4'),
    'app/packages/lib/.github/workflows/publish.yml': workflowSteps('pnpm/action-setup@v4'),
  });
  const previousDirectory = process.cwd();
  process.chdir(workspace);
  let findings: ReturnType<typeof unpinnedFindings>;
  try {
    findings = unpinnedFindings(path.join(workspace, 'app'));
  } finally {
    // The temporary folder is removed after the test, which Windows refuses while it is the working directory.
    process.chdir(previousDirectory);
  }
  assert.equal(findings.length, 2);
  for (const finding of findings) assert.doesNotMatch(finding.contextualReason ?? '', /never executes/, finding.file);
});

function git(root: string, ...args: string[]) {
  const run = spawnSync('git', ['-C', root, ...args], { encoding: 'utf8', windowsHide: true });
  assert.equal(run.status, 0, run.stderr);
}
