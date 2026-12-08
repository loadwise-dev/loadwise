// Welcome pages rendered by the Hono and SvelteKit parts of the settings service.
import { Hono } from 'hono';
import type { RequestEvent } from '@sveltejs/kit';

const app = new Hono();

app.get('/welcome', (c) => c.html(`<h1>Welcome ${c.req.query('name')}</h1>`)); // expect: reflected-xss-response

app.get('/welcome/text', (c) => c.text(`<h1>Welcome ${c.req.query('name')}</h1>`)); // clean: reflected-xss-response

export async function GET({ url }: RequestEvent) {
  const name = url.searchParams.get('name');
  return new Response(`<h1>Welcome ${name}</h1>`, { headers: { 'Content-Type': 'text/html' } }); // expect: reflected-xss-response
}

export async function POST({ url }: RequestEvent) {
  const name = url.searchParams.get('name');
  return new Response(`<h1>Welcome ${name}</h1>`, { headers: { 'Content-Type': 'text/plain' } }); // clean: reflected-xss-response
}

export default app;
