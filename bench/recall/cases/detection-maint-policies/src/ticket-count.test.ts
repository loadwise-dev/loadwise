import assert from 'node:assert/strict';
import test from 'node:test';
import { TicketCount } from './domain/ticket-count.js';

// expect-next: focused-test-committed
test.only('starts empty', () => {
  assert.equal(new TicketCount().size(), 0);
});

// clean-next: focused-test-committed
test('counts added tickets', () => {
  const count = new TicketCount();
  count.add();
  console.log('Current ticket count', count.size()); // clean: stray-console
  assert.equal(count.size(), 1);
});
