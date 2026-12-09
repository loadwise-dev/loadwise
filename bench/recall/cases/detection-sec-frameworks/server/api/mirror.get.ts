// Nuxt server route whose handler is declared apart and passed by name; getQuery is auto-imported.
const API_ORIGIN = 'https://api.partner.example.com';

async function mirror(event) {
  const { source } = getQuery(event);
  const upstream = await fetch(String(source)); // expect: ssrf-request-url
  const health = await fetch(`${API_ORIGIN}/health`); // clean: ssrf-request-url
  return { upstream: await upstream.text(), healthy: health.ok };
}

export default defineEventHandler(mirror);
