import { test } from 'node:test';
import assert from 'node:assert/strict';
import { bindingNameBefore, isPlaceholderBindingName } from '../../lib/security/private-key-body.js';

test('the binding name is the last identifier before a colon or equals sign', () => {
  assert.equal(bindingNameBefore('const privateKey = "'), 'privateKey');
  assert.equal(bindingNameBefore('{ first: 1, "second-key": `'), 'second-key');
  assert.equal(bindingNameBefore('9-1_key  :'), '_key');
  assert.equal(bindingNameBefore('privateKey ('), undefined);
  assert.equal(bindingNameBefore('123 ='), undefined);
});

test('placeholder words are found in camel case, acronym and separated names', () => {
  assert.equal(isPlaceholderBindingName('keyPlaceholder'), true);
  assert.equal(isPlaceholderBindingName('KEY_PLACEHOLDER'), true);
  assert.equal(isPlaceholderBindingName('RSAPlaceholderKey'), true);
  assert.equal(isPlaceholderBindingName('stakeholder'), false);
});

test('long runs of name characters are scanned in linear time', () => {
  assert.equal(bindingNameBefore('a'.repeat(200_000)), undefined);
  assert.equal(isPlaceholderBindingName('A'.repeat(200_000)), false);
});
