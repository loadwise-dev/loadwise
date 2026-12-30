import { test } from 'node:test';

declare function pollQueue(): void;
declare function waitForMessage(): Promise<void>;

test('refreshes the queue', async () => {
  const timer = setInterval(pollQueue, 500);
  await waitForMessage();
  clearInterval(timer); // expect: test-cleanup-after-await
});

test('always stops refreshing the queue', async () => {
  const timer = setInterval(pollQueue, 500);
  try {
    await waitForMessage();
  } finally {
    clearInterval(timer); // clean: test-cleanup-after-await
  }
});
