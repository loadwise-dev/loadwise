import assert from 'node:assert/strict';
import test from 'node:test';
import { checkGitlabCi, isGitlabCiFile } from '../../lib/security/files/gitlab-ci.js';
import { assertLinearTime } from '../shared/linear-time.js';

const pipeline = '.gitlab-ci.yml';
const sha = '0123456789abcdef0123456789abcdef01234567';

function rules(text: string, file = pipeline) {
  return checkGitlabCi(file, text).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

// The sink and variable of each script-injection finding for one script line.
function sinks(line: string) {
  return checkGitlabCi(pipeline, `job:\n  script:\n    - ${JSON.stringify(line)}`)
    .filter(({ ruleId }) => ruleId === 'gitlab-ci-script-injection')
    .map(({ message }) => {
      const [, variable, sink] = /^`\$(\w+)` .*? and `([^`]+)` parses/.exec(message) ?? [];
      return `${sink}:${variable}`;
    });
}

test('GitLab CI paths are recognised by name', () => {
  for (const file of ['.gitlab-ci.yml', 'services/api/.gitlab-ci.yaml', 'ci\\deploy.gitlab-ci.yml'])
    assert.ok(isGitlabCiFile(file), file);
  for (const file of ['gitlab-ci.yml', '.gitlab/ci/build.yml', '.gitlab-ci.yml.bak'])
    assert.ok(!isGitlabCiFile(file), file);
  assert.deepEqual(rules('build:\n  script: eval "$CI_COMMIT_MESSAGE"', 'ci.yml'), []);
});

test('untrusted text handed to eval, sh -c or inline code is reported on its line', () => {
  const text = [
    'build:',
    '  script:',
    '    - eval "echo $CI_COMMIT_MESSAGE"',
    '    - bash -c "git log $CI_COMMIT_REF_NAME"',
    '    - |',
    '      echo start',
    '      python3 -c "print(\'${CI_MERGE_REQUEST_TITLE}\')"',
    '  before_script:',
    '    - cd app && sh -ec "deploy $CI_MERGE_REQUEST_SOURCE_BRANCH_NAME"',
    'default:',
    '  after_script:',
    '    - node -e "console.log(\'$CI_COMMIT_TITLE\')"',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'gitlab-ci-script-injection:3',
    'gitlab-ci-script-injection:4',
    'gitlab-ci-script-injection:7',
    'gitlab-ci-script-injection:9',
    'gitlab-ci-script-injection:12',
  ]);
  const [first] = checkGitlabCi(pipeline, text);
  assert.equal(first.column, 18);
  assert.match(first.message, /\$CI_COMMIT_MESSAGE.*`eval`/);
});

test('shell expansion that the shell treats as data passes', () => {
  const text = [
    'build:',
    '  script:',
    '    - echo "$CI_COMMIT_MESSAGE"',
    '    - git commit -m $CI_COMMIT_TITLE',
    '    - eval "$(ssh-agent -s)" && git push origin "$CI_COMMIT_BRANCH"',
    '    - eval \'echo "$CI_COMMIT_MESSAGE"\'',
    '    - eval "echo \\$CI_COMMIT_MESSAGE"',
    '    - sh -c \'echo "$1"\' _ "$CI_COMMIT_MESSAGE"',
    '    - python3 -c "import sys; print(sys.argv[1])" "$CI_COMMIT_REF_NAME"',
    '    - ./build.sh -c "$CI_COMMIT_BRANCH"',
    '    - echo "eval $CI_COMMIT_MESSAGE"',
    '    - sh -c "echo $CI_COMMIT_REF_SLUG $CI_COMMIT_SHA"',
    '  variables:',
    '    script: eval "$CI_COMMIT_MESSAGE"',
  ].join('\n');
  assert.deepEqual(rules(text), []);
});

test('the shell analysis tracks quotes, substitutions and command ends', () => {
  assert.deepEqual(sinks('eval $CI_COMMIT_MESSAGE'), ['eval:CI_COMMIT_MESSAGE']);
  assert.deepEqual(sinks('/bin/sh -c "x $CI_COMMIT_BRANCH"; echo $CI_COMMIT_BRANCH'), ['sh -c:CI_COMMIT_BRANCH']);
  assert.deepEqual(sinks('eval "$(cmd $CI_COMMIT_MESSAGE)"'), []);
  assert.deepEqual(sinks('eval x # $CI_COMMIT_MESSAGE'), []);
  assert.deepEqual(sinks('if true; then eval "$CI_COMMIT_MESSAGE"; fi'), ['eval:CI_COMMIT_MESSAGE']);
  assert.deepEqual(sinks('perl -ne "print $CI_COMMIT_MESSAGE"'), ['perl -ne:CI_COMMIT_MESSAGE']);
  assert.deepEqual(sinks('pwsh -Command "Write-Host $CI_COMMIT_MESSAGE"'), ['pwsh -Command:CI_COMMIT_MESSAGE']);
  assert.deepEqual(sinks('pwsh -Command Write-Host "$CI_COMMIT_MESSAGE"; echo $CI_COMMIT_TITLE'), [
    'pwsh -Command:CI_COMMIT_MESSAGE',
  ]);
  assert.deepEqual(sinks('sh -c -- "echo $CI_COMMIT_TITLE" "$CI_COMMIT_BRANCH"'), ['sh -c --:CI_COMMIT_TITLE']);
  assert.deepEqual(sinks('sh -c -- "echo $1" _ "$CI_COMMIT_TITLE"'), []);
  assert.deepEqual(sinks('echo $CI_COMMIT_MESSAGEX | eval cat'), []);
});

test('interpreter names only count in command position, including executable paths', () => {
  assert.deepEqual(sinks('echo bash -c "$CI_COMMIT_TITLE"'), []);
  assert.deepEqual(sinks('echo sudo bash -c "$CI_COMMIT_TITLE"'), []);
  assert.deepEqual(sinks('shell=/bin/bash -c "$CI_COMMIT_TITLE"'), []);
  assert.deepEqual(sinks('printf %s /usr/bin/node -e "$CI_COMMIT_TITLE"'), []);
  assert.deepEqual(sinks('cd src && /usr/bin/node -e "$CI_COMMIT_TITLE"'), ['node -e:CI_COMMIT_TITLE']);
  assert.deepEqual(sinks('if sudo -E bash -c "$CI_COMMIT_TITLE"; then true; fi'), ['bash -c:CI_COMMIT_TITLE']);
  assert.deepEqual(sinks('env NAME="a b" bash -c "$CI_COMMIT_TITLE"'), ['bash -c:CI_COMMIT_TITLE']);
});

test('substitutions end at the matching unquoted parenthesis', () => {
  assert.deepEqual(sinks('eval $((1+2)) "$CI_COMMIT_TITLE"'), ['eval:CI_COMMIT_TITLE']);
  assert.deepEqual(sinks('eval "$(cmd "$(helper)" $CI_COMMIT_TITLE)"'), []);
  assert.deepEqual(sinks(`eval "$(cmd ')' $CI_COMMIT_TITLE)"`), []);
  assert.deepEqual(sinks('eval "$(cmd \\) $CI_COMMIT_TITLE)"'), []);
  assert.deepEqual(sinks('eval "$(echo "$(helper)" "$CI_COMMIT_TITLE")"'), ['eval:CI_COMMIT_TITLE']);
  assert.deepEqual(sinks('eval "$(cmd $(helper)) $CI_COMMIT_TITLE"'), ['eval:CI_COMMIT_TITLE']);
});

test('echo and printf substitutions carry untrusted text into eval and inline code', () => {
  assert.deepEqual(sinks(`eval "$(printf '%s' "$CI_COMMIT_MESSAGE")"`), ['eval:CI_COMMIT_MESSAGE']);
  assert.deepEqual(sinks('eval `echo $CI_COMMIT_BRANCH`'), ['eval:CI_COMMIT_BRANCH']);
  assert.deepEqual(sinks('sh -c "$(echo "$CI_COMMIT_TITLE" | tr a-z A-Z)"'), ['sh -c:CI_COMMIT_TITLE']);
  assert.deepEqual(sinks('eval "x=1; $(echo $CI_COMMIT_MESSAGE)"'), ['eval:CI_COMMIT_MESSAGE']);
  // Look-alikes: other commands print their own output, single quotes keep the name literal, and a
  // substitution outside the sink's argument is never parsed again.
  assert.deepEqual(sinks('eval "$(git log -1 --format=%s "$CI_COMMIT_SHA" $CI_COMMIT_MESSAGE)"'), []);
  assert.deepEqual(sinks(`eval "$(printf '%s' '$CI_COMMIT_MESSAGE')"`), []);
  assert.deepEqual(sinks('sh -c "make" "$(echo $CI_COMMIT_MESSAGE)"'), []);
  assert.deepEqual(sinks('echo "$(echo $CI_COMMIT_MESSAGE)"; eval "$DEPLOY"'), []);
  // Output quoted as one word, assigned, or sent elsewhere never reaches eval as code.
  assert.deepEqual(sinks(`eval "deploy $(printf '%q' "$CI_COMMIT_MESSAGE")"`), []);
  assert.deepEqual(sinks(`eval "$(printf -v msg '%s' "$CI_COMMIT_MESSAGE")"`), []);
  assert.deepEqual(sinks(`eval "$(printf '%s' "$CI_COMMIT_MESSAGE" >/dev/null)"`), []);
  assert.deepEqual(sinks('eval "$(echo $CI_COMMIT_MESSAGE &> log.txt)"'), []);
  assert.deepEqual(sinks('eval "$(echo $CI_COMMIT_MESSAGE 2>/dev/null)"'), ['eval:CI_COMMIT_MESSAGE']);
  assertLinearTime((scale) =>
    checkGitlabCi(
      pipeline,
      `job:\n  script:\n    - eval ${'$(echo x)`printf y` eval '.repeat(20_000 * scale)}${'$(x'.repeat(20_000 * scale)}`,
    ),
  );
});

test('includes from another project, a URL or a component on a moving ref are reported', () => {
  const text = [
    'include:',
    '  - project: my-group/ci-templates',
    '    file: /build.yml',
    '  - project: my-group/ci-templates',
    '    ref: main',
    '    file: /deploy.yml',
    '  - remote: https://example.com/ci/build.yml',
    '  - https://example.com/ci/test.yml',
    '  - component: gitlab.com/my-group/components/lint@~latest',
    '  - component: gitlab.com/my-group/components/scan@main',
    'build:',
    '  script: make',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'gitlab-ci-unpinned-include:2',
    'gitlab-ci-unpinned-include:4',
    'gitlab-ci-unpinned-include:7',
    'gitlab-ci-unpinned-include:8',
    'gitlab-ci-unpinned-include:9',
    'gitlab-ci-unpinned-include:10',
  ]);
  assert.deepEqual(rules('include:\n  project: a/b\n  file: x.yml'), ['gitlab-ci-unpinned-include:2']);
});

test('pinned, local and same-project includes pass', () => {
  const text = [
    'spec:',
    '  inputs:',
    '    stage: { default: test }',
    '---',
    'include:',
    '  - local: /ci/build.yml',
    '  - /ci/test.yml',
    '  - template: Security/SAST.gitlab-ci.yml',
    '  - project: my-group/ci-templates',
    '    ref: v1.4.0',
    '    file: /build.yml',
    `  - project: my-group/ci-templates\n    ref: ${sha}\n    file: /a.yml`,
    '  - project: $CI_PROJECT_PATH',
    '    file: /self.yml',
    '  - remote: https://example.com/ci/build.yml',
    '    integrity: sha256-L3/GAoKaw0Arw6hDCKeKQlV1QPEgHYxGBHsH4zG1IY8=',
    `  - https://gitlab.com/group/project/-/raw/${sha}/ci.yml`,
    '  - component: gitlab.com/my-group/components/lint@1.2.0',
    '  - component: $CI_SERVER_FQDN/$CI_PROJECT_PATH/lint@$CI_COMMIT_SHA',
  ].join('\n');
  assert.deepEqual(rules(text), []);
});

test('job images without a tag or on :latest are reported', () => {
  const text = [
    'image: node',
    'default:',
    '  image: { name: "alpine:latest", entrypoint: [""] }',
    'build:',
    '  image: registry.example.com:5000/team/builder',
    '  script: make',
    'test:',
    '  image: node:22.11-alpine',
    '  script: npm test',
    'scan:',
    '  image: $CI_REGISTRY_IMAGE/scanner',
    '  script: scan',
    'pinned:',
    '  image: node@sha256:0000000000000000000000000000000000000000000000000000000000000000',
    '  script: make',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'gitlab-ci-unpinned-image:1',
    'gitlab-ci-unpinned-image:3',
    'gitlab-ci-unpinned-image:5',
  ]);
});

test('unparseable YAML and large adversarial scripts finish quickly', () => {
  assert.deepEqual(rules('build: [unclosed'), []);
  assertLinearTime((scale) => {
    const longLine = `    - ${'eval '.repeat(40_000 * scale)}${'"'.repeat(20_000 * scale)}${'$CI_COMMIT_MESSAGE'.repeat(5_000 * scale)}`;
    const flags = `    - sh -${'c'.repeat(100_000 * scale)}x`;
    const nested = `    - ${'$('.repeat(50_000 * scale)}`;
    const text = ['build:', '  script:', longLine, flags, nested, `    - ${'bash -c '.repeat(30_000 * scale)}`].join(
      '\n',
    );
    checkGitlabCi(pipeline, text);
  });
});
