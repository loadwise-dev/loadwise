import assert from 'node:assert/strict';
import { test } from 'node:test';
import { secReport } from './helpers.js';

test('the project scan reads Terraform files and reports them with HCL examples', (context) => {
  const { findings } = secReport(context, {
    'infra/main.tf': 'resource "aws_db_instance" "main" {\n  publicly_accessible = true\n}\n',
  });
  const finding = findings.find(({ ruleId }) => ruleId === 'terraform-database-publicly-accessible');
  assert.equal(finding?.line, 2);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'hcl');
});
