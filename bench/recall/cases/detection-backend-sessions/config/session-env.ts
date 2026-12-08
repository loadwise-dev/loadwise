import { defineConfig, stores } from '@adonisjs/session';

declare const env: { get(name: string): 'cookie' | 'memory' };

export default defineConfig({
  enabled: true,
  store: env.get('SESSION_DRIVER'), // clean: session-memory-store
  stores: { cookie: stores.cookie() },
});
