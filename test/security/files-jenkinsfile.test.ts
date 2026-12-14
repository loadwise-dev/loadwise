import assert from 'node:assert/strict';
import test from 'node:test';
import { checkJenkinsfile, isJenkinsfile } from '../../lib/security/files/jenkinsfile.js';
import { scanProjectFiles } from '../../lib/security/files/index.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { tempProject } from '../shared/temp-project.js';

function rules(text: string) {
  return checkJenkinsfile(text).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('Jenkinsfile names are recognised', () => {
  for (const file of ['Jenkinsfile', 'ci/Jenkinsfile.release', 'deploy.jenkinsfile', 'jobs\\nightly.Jenkinsfile'])
    assert.ok(isJenkinsfile(file), file);
  for (const file of ['Jenkinsfile-notes.md', 'jenkins.groovy', 'README.jenkinsfile.md'])
    assert.ok(!isJenkinsfile(file), file);
});

test('branch names, pull request fields and build parameters in GString shell steps are reported', () => {
  const text = [
    'pipeline {',
    '  agent any',
    '  stages {',
    "    stage('Build') {",
    '      steps {',
    '        sh "git checkout ${env.BRANCH_NAME}"',
    '        sh(script: "echo $CHANGE_TITLE", label: "title")',
    '        bat "deploy.cmd ${params.TARGET}"',
    '        sh """',
    '          echo building',
    '          ./notify.sh "${env.CHANGE_BRANCH}"',
    '        """',
    '        powershell(returnStdout: true, script: "Write-Output ${params[\'NOTE\']}")',
    '        sh script: "git tag ${TAG_NAME}"',
    '      }',
    '    }',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'jenkinsfile-script-injection:6',
    'jenkinsfile-script-injection:7',
    'jenkinsfile-script-injection:8',
    'jenkinsfile-script-injection:11',
    'jenkinsfile-script-injection:13',
    'jenkinsfile-script-injection:14',
  ]);
  assert.match(checkJenkinsfile(text)[0].message, /env\.BRANCH_NAME/);
});

test('single quotes, escaped dollars, labels, trusted values and constrained parameters pass', () => {
  const text = [
    'pipeline {',
    '  parameters {',
    "    booleanParam(name: 'DRY_RUN', defaultValue: true)",
    "    choice(choices: ['dev', 'prod'], name: 'ENVIRONMENT')",
    "    string(name: 'VERSION')",
    '  }',
    '  stages {',
    "    stage('Build') {",
    '      steps {',
    '        sh \'git checkout "$BRANCH_NAME"\'',
    "        sh '''",
    '          echo "${CHANGE_TITLE}"',
    "        '''",
    '        sh "git checkout \\${BRANCH_NAME}"',
    '        sh(label: "Deploy ${params.VERSION}", script: \'./deploy.sh "$VERSION"\')',
    '        sh "make build NUMBER=${env.BUILD_NUMBER} COMMIT=${GIT_COMMIT}"',
    '        sh "./deploy.sh --dry-run=${params.DRY_RUN} --env=${params.ENVIRONMENT}"',
    "        sh \"echo ${env.BRANCH_NAME == 'main' ? 'release' : 'snapshot'}\"",
    '        echo "Building ${env.BRANCH_NAME}"',
    '        // sh "git checkout ${env.BRANCH_NAME}"',
    '        script { def sh = "x ${params.VERSION}" }',
    '      }',
    '    }',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), []);
});

test('credentials interpolated by Groovy inside withCredentials are reported', () => {
  const text = [
    'node {',
    "  withCredentials([usernamePassword(credentialsId: 'repo', usernameVariable: 'USER', passwordVariable: 'PASS'),",
    "                   string(credentialsId: 'token', variable: 'TOKEN'),",
    "                   file(credentialsId: 'kubeconfig', variable: 'KUBECONFIG')]) {",
    '    sh "curl -u ${USER}:${PASS} https://repo.example.com"',
    '    sh "curl -H \'Authorization: Bearer $TOKEN\' https://api.example.com"',
    '    sh "kubectl --kubeconfig ${KUBECONFIG} get pods"',
    "    sh 'curl -u $USER:$PASS https://repo.example.com'",
    '    sh "echo token length ${TOKEN.length()}"',
    '  }',
    '  sh "echo ${PASS}"',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), ['jenkinsfile-credential-interpolation:5', 'jenkinsfile-credential-interpolation:6']);
  assert.match(checkJenkinsfile(text)[0].message, /credential PASS/);
});

test('triple-double-quoted credential names bind inside the withCredentials block', () => {
  const text = [
    'withCredentials([string(credentialsId: "id", variable: """MY_TOKEN""")]) {',
    '  sh "deploy $MY_TOKEN"',
    '}',
    'sh "deploy $MY_TOKEN"',
  ].join('\n');
  assert.deepEqual(rules(text), ['jenkinsfile-credential-interpolation:2']);
});

test('quoted comparisons and nested ternaries do not hide interpolated results', () => {
  const text = [
    "withCredentials([string(credentialsId: 'id', variable: 'TOKEN')]) {",
    '  sh "echo ${\'arg==\' + params.VALUE}"',
    '  sh "echo ${\'arg==\' + TOKEN}"',
    "  sh \"echo ${'arg=' + (params.MODE == 'custom' ? params.VALUE : 'fixed')}\"",
    "  sh \"echo ${'arg=' + (params.MODE == 'custom' ? TOKEN : 'fixed')}\"",
    "  sh \"echo ${'arg=' + (params.MODE == 'custom' ? 'one' : 'two')}\"",
    "  sh \"echo ${'TOKEN'} ${'params.VALUE'}\"",
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'jenkinsfile-script-injection:2',
    'jenkinsfile-credential-interpolation:3',
    'jenkinsfile-script-injection:4',
    'jenkinsfile-credential-interpolation:5',
  ]);
});

test('each result of a ternary is checked, but not its condition', () => {
  const text = [
    'node {',
    "  withCredentials([string(credentialsId: 'token', variable: 'TOKEN')]) {",
    '    sh "deploy.sh ${params.DEPLOY ? params.TARGET : \'none\'}"',
    '    sh "git checkout ${env.CHANGE_ID ? env.CHANGE_BRANCH : \'main\'}"',
    "    sh \"echo ${ready ? 'go' : (params.FORCE ? 'force' : params.NOTE)}\"",
    "    sh \"echo ${a ? 'x' : b ? 'y' : env.BRANCH_NAME}\"",
    "    sh \"curl -H 'Auth: ${TOKEN ? TOKEN : ''}' https://api.example.com\"",
    "    sh \"echo ${params.TARGET ? 'set' : 'unset'} ${env.BRANCH_NAME == 'main' ? \"r:${BUILD_ID}\" : 'x'}\"",
    "    sh \"echo ${TOKEN ? 'with token' : 'without token'} ${params.MODE ?: 'dev'}\"",
    "    sh \"echo ${params.TARGET?.trim() ? 'a:b' : 'c'} ${(params.X ? params.Y : 'z')}\"",
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'jenkinsfile-script-injection:3',
    'jenkinsfile-script-injection:4',
    'jenkinsfile-script-injection:5',
    'jenkinsfile-script-injection:6',
    'jenkinsfile-credential-interpolation:7',
    'jenkinsfile-script-injection:9',
    'jenkinsfile-script-injection:10',
  ]);
  assert.match(checkJenkinsfile(text)[0].message, /params\.TARGET/);
});

test('credentials bound in a declarative environment block are reported within its stage', () => {
  const text = [
    'pipeline {',
    '  stages {',
    "    stage('Publish') {",
    '      environment {',
    "        NPM = credentials('npm-token')",
    "        REGISTRY = credentials('registry-login')",
    '      }',
    '      steps {',
    '        sh "npm publish --token ${NPM}"',
    '        sh "docker login -p $REGISTRY_PSW -u $REGISTRY_USR"',
    "        sh 'npm publish --token $NPM'",
    '      }',
    '    }',
    "    stage('Other') {",
    '      steps { sh "echo ${NPM}" }',
    '    }',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), ['jenkinsfile-credential-interpolation:9', 'jenkinsfile-credential-interpolation:10']);
});

test('the scanner stays linear on adversarial input', () => {
  const inputs = [
    (scale: number) => 'sh "${'.repeat(100_000 * scale),
    (scale: number) => 'sh "' + '$a.'.repeat(100_000 * scale),
    (scale: number) => 'withCredentials(['.repeat(50_000 * scale),
    (scale: number) => 'environment {'.repeat(50_000 * scale),
    (scale: number) => "booleanParam(name: 'X'".repeat(50_000 * scale),
    (scale: number) => '/*'.repeat(100_000 * scale),
    (scale: number) => 'sh "${' + 'a ? (b : '.repeat(25_000 * scale) + 'c ? d : e'.repeat(25_000 * scale) + '}"',
  ];
  for (const input of inputs) {
    assertLinearTime((scale) => checkJenkinsfile(input(scale)), input(1).slice(0, 20));
  }
});

test('many shell steps under many file-wide credential bindings are scanned in linear time', () => {
  const count = (scale: number) => 4000 * scale;
  const pipeline = (scale: number) => {
    const bindings = Array.from({ length: count(scale) }, (_, index) => `A${index} = credentials('x')`);
    const steps = Array.from({ length: count(scale) }, () => 'sh "x"');
    return ['environment {', ...bindings, '}', ...steps, 'sh "echo ${A0}"'].join('\n');
  };
  for (const scale of [1, 2])
    assert.deepEqual(rules(pipeline(scale)), [`jenkinsfile-credential-interpolation:${count(scale) * 2 + 3}`]);
  assertLinearTime((scale) => checkJenkinsfile(pipeline(scale)));
});

test('the project scan reads Jenkinsfiles and reports them with Groovy examples', (context) => {
  const root = tempProject(context, { Jenkinsfile: 'node {\n  sh "git checkout ${env.BRANCH_NAME}"\n}\n' });
  const finding = scanProjectFiles([root]).findings.find(({ ruleId }) => ruleId === 'jenkinsfile-script-injection');
  assert.equal(finding?.line, 2);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'groovy');
});
