import assert from 'node:assert/strict';
import { test } from 'node:test';
import { secReport } from './helpers.js';

test('the project scan reads Jenkinsfiles and reports them with Groovy examples', (context) => {
  const { findings } = secReport(context, { Jenkinsfile: 'node {\n  sh "git checkout ${env.BRANCH_NAME}"\n}\n' });
  const finding = findings.find(({ ruleId }) => ruleId === 'jenkinsfile-script-injection');
  assert.equal(finding?.line, 2);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'groovy');
});
