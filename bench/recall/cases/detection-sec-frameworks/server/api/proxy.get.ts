// Nuxt server route: getQuery, getRouterParam and defineEventHandler are auto-imported.
const API_ORIGIN = 'https://api.partner.example.com';

export default defineEventHandler(async (event) => {
  const { url } = getQuery(event);
  const upstream = await fetch(String(url)); // expect: ssrf-request-url
  const item = await fetch(`${API_ORIGIN}/items/${encodeURIComponent(getRouterParam(event, 'id'))}`); // clean: ssrf-request-url
  return { upstream: await upstream.text(), item: await item.json() };
});
