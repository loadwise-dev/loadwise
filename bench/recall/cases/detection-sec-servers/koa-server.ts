// Koa shop backend with koa-session cookies and routes that act on the signed-in user.
import Koa from 'koa';
import session from 'koa-session';
import Router from '@koa/router';
import { placeOrder, saveTheme, submitFeedback } from './shop.js';

const app = new Koa();
app.keys = [process.env.SESSION_KEY ?? 'dev'];
app.use(session(app));

const router = new Router();
// expect-next: express-cookie-auth-missing-csrf
router.post('/orders', async (ctx) => {
  ctx.body = await placeOrder(ctx.session.userId, ctx.request.body);
});

// expect-next: express-cookie-auth-missing-csrf
router.delete('/orders/:id', async (ctx) => {
  ctx.body = await placeOrder(ctx.cookies.get('sid'), ctx.params.id);
});

// clean-next: express-cookie-auth-missing-csrf
router.post('/login', async (ctx) => {
  ctx.session.userId = await submitFeedback(ctx.request.body);
});

// clean-next: express-cookie-auth-missing-csrf
router.post('/theme', async (ctx) => {
  ctx.body = await saveTheme(ctx.cookies.get('theme'));
});

// clean-next: express-cookie-auth-missing-csrf
router.get('/orders', async (ctx) => {
  ctx.body = ctx.session.userId;
});

app.use(router.routes());
app.listen(3002); // expect: express-missing-helmet expect: express-missing-compression
