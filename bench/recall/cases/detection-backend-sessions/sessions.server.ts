import { createCookieSessionStorage, createMemorySessionStorage } from '@remix-run/node';

const cookie = { name: '__session', httpOnly: true, sameSite: 'lax' as const };

export const memoryStorage = createMemorySessionStorage({ cookie }); // expect: session-memory-store

export const storage =
  process.env.NODE_ENV === 'test'
    ? createMemorySessionStorage({ cookie }) // clean: session-memory-store
    : createCookieSessionStorage({ cookie });
