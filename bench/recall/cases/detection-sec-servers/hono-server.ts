// Hono on Node with cookie sessions read through hono/cookie.
import { serve } from '@hono/node-server';
import { Hono } from 'hono';
import { getCookie } from 'hono/cookie';
import { placeOrder, saveTheme } from './shop.js';

const app = new Hono();

// expect-next: express-cookie-auth-missing-csrf
app.post('/transfer', async (c) => {
  const session = getCookie(c, 'session');
  return c.json(await placeOrder(session, await c.req.json()));
});

// clean-next: express-cookie-auth-missing-csrf
app.post('/theme', async (c) => c.json(await saveTheme(getCookie(c, 'theme'))));

// clean-next: express-cookie-auth-missing-csrf
app.get('/me', (c) => c.json({ session: getCookie(c, 'session') }));

serve({ fetch: app.fetch, port: 3003 }); // expect: express-missing-helmet expect: express-missing-compression
