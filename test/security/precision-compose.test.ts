import assert from 'node:assert/strict';
import { test } from 'node:test';
import { checkCompose } from '../../lib/security/files/compose.js';

const throwawayPassword = 'throwawaySecret42';

test('Compose flow sequences check each assignment, skipping placeholders and pass-through names', () => {
  const source = [
    'services:',
    '  api:',
    '    environment: [PORT=3000, API_TOKEN=' + throwawayPassword + ', DB_PASSWORD]',
    '  worker:',
    '    environment: [',
    '      "DB_PASSWORD=${DB_PASSWORD}",',
    '      "JWT_SECRET=' + throwawayPassword + '"',
    '    ]',
  ].join('\n');
  const findings = checkCompose(source);
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [
      [3, 30],
      [7, 7],
    ],
  );
  assert.ok(findings.every(({ message }) => !message.includes(throwawayPassword)));
});

test('multiline Compose values report the key once and keep literal contents private', () => {
  const source = [
    'services:',
    '  api:',
    '    environment:',
    '      API_TOKEN: |-',
    `        ${throwawayPassword}`,
    '      JWT_SECRET: >',
    '        aLonger',
    '        foldedValue',
    '      DB_PASSWORD: |',
    '        ${DB_PASSWORD}',
    '  worker:',
    '    environment: {',
    '      PUBLIC_NOTE: "API_TOKEN: not a setting",',
    `      API_TOKEN: "${throwawayPassword}", # rotation`,
    '      DB_PASSWORD: "${DB_PASSWORD}"',
    '    }',
    '  other:',
    '    environment:',
    '      - |-',
    `        JWT_SECRET=${throwawayPassword}`,
  ].join('\n');
  const findings = checkCompose(source);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4, 6, 14, 19],
  );
  assert.ok(!JSON.stringify(findings).includes(throwawayPassword));
});

test('credentials of a stock datastore container are contextual, whichever side of environment the image is on', () => {
  const imageFirst = `services:\n  db:\n    image: postgres:16\n    environment:\n      POSTGRES_PASSWORD: ${throwawayPassword}\n`;
  const imageLast = `services:\n  db:\n    environment:\n      POSTGRES_PASSWORD: ${throwawayPassword}\n    image: bitnami/postgresql:16\n`;
  for (const text of [imageFirst, imageLast]) {
    const findings = checkCompose(text);
    assert.equal(findings.length, 1);
    assert.ok(findings[0].contextualReason);
  }
});

test('a secret on an application service stays a plain finding and does not inherit a neighbour datastore image', () => {
  const text = `services:\n  db:\n    image: postgres:16\n  api:\n    image: my-api\n    environment:\n      JWT_SECRET: ${throwawayPassword}\n`;
  const findings = checkCompose(text);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
});

test('indentless compose environment sequences are scanned while stopping at sibling keys', () => {
  const text = [
    'services:',
    '  api:',
    '    image: my-api',
    '    environment:',
    '    - NODE_ENV=production',
    `    - JWT_SECRET=${throwawayPassword}`,
    '    labels:',
    `      API_TOKEN: ${throwawayPassword}`,
  ].join('\n');
  const findings = checkCompose(text);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].ruleId, 'compose-hardcoded-secret');
  assert.equal(findings[0].line, 6);
  assert.equal(findings[0].contextualReason, undefined);
  assert.ok(!JSON.stringify(findings).includes(throwawayPassword));
});

test('block scalar list items under environment are not read as entries, indented or indentless', () => {
  for (const dash of ['    ', '      ']) {
    const text = [
      'services:',
      '  api:',
      '    environment:',
      `${dash}- |`,
      `${dash}  PUBLIC_MESSAGE=Allowed setting`,
      `${dash}  API_TOKEN: ${throwawayPassword}`,
      `${dash}- JWT_SECRET=${throwawayPassword}`,
    ].join('\n');
    const findings = checkCompose(text);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].ruleId, 'compose-hardcoded-secret');
    assert.equal(findings[0].line, 7);
  }
});

test('multiline quoted list items under environment are not read as entries, and scanning resumes after them', () => {
  for (const [quote, text] of [
    ['"', 'Allowed setting'],
    ["'", "Allowed ''setting''"],
  ]) {
    const compose = [
      'services:',
      '  api:',
      '    environment:',
      `    - ${quote}PUBLIC_MESSAGE=${text}`,
      `      API_TOKEN: ${throwawayPassword}`,
      `      ${quote}`,
      `    - JWT_SECRET=${throwawayPassword}`,
    ].join('\n');
    const findings = checkCompose(compose);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].ruleId, 'compose-hardcoded-secret');
    assert.equal(findings[0].line, 7);
  }
});
