import { defineConfig, stores } from '@adonisjs/session';

export default defineConfig({
  enabled: true,
  cookieName: 'adonis-session',
  store: 'memory', // expect: session-memory-store
  stores: { cookie: stores.cookie() },
});
