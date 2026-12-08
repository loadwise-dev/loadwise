// CORS policies for the API: a Hono app, an AdonisJS config and a fetch-style route handler.
import { Hono } from 'hono';
import { cors } from 'hono/cors';
import { defineConfig } from '@adonisjs/cors';

const trustedOrigins = ['https://app.example.com', 'https://admin.example.com'];

export const api = new Hono();

api.use(
  '/api/*',
  cors({
    origin: (origin) => origin, // expect: cors-credentials-any-origin
    credentials: true,
  }),
);

api.use(
  '/partner/*',
  cors({
    origin: (origin) => (trustedOrigins.includes(origin) ? origin : null), // clean: cors-credentials-any-origin
    credentials: true,
  }),
);

export const corsConfig = defineConfig({
  enabled: true,
  origin: true, // expect: cors-credentials-any-origin
  methods: ['GET', 'HEAD', 'POST', 'PUT', 'DELETE'],
});

export const partnerCorsConfig = defineConfig({
  origin: trustedOrigins, // clean: cors-credentials-any-origin
  credentials: true,
});

export function GET(request: Request) {
  return Response.json(
    { ok: true },
    {
      headers: {
        'Access-Control-Allow-Origin': request.headers.get('origin') ?? '', // expect: cors-credentials-any-origin
        'Access-Control-Allow-Credentials': 'true',
      },
    },
  );
}

export function OPTIONS(request: Request) {
  const origin = request.headers.get('origin') ?? '';
  if (!trustedOrigins.includes(origin)) return new Response(null, { status: 403 });
  return new Response(null, {
    status: 204,
    headers: {
      'Access-Control-Allow-Origin': origin, // clean: cors-credentials-any-origin
      'Access-Control-Allow-Credentials': 'true',
    },
  });
}
