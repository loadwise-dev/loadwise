import { defineConfig, stores } from '@adonisjs/session';

export default defineConfig({
  enabled: true,
  cookieName: 'adonis-session',
  store: 'memory', // expect: session-memory-store
  stores: { cookie: stores.cookie() },
});

const options = {
  store: 'memory', // expect: session-memory-store
  stores: { cookie: stores.cookie() },
} as const;
export const memoryConfig = defineConfig(options);

export const sharedConfig = defineConfig({
  store: 'memory', // clean: session-memory-store
  ...{ store: 'cookie' },
});
