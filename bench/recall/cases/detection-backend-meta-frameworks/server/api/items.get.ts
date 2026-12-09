// A Nuxt server route with auto-imported h3 helpers. A validated query stays quiet.
const items: string[] = [];

export default defineEventHandler(async (event) => {
  const page = items.slice(0, Number(getQuery(event).limit)); // expect: request-number-unvalidated
  const checked = items.slice(0, Number((await getValidatedQuery(event, parseLimit)).limit)); // clean: request-number-unvalidated
  return { page, checked };
});

function parseLimit(query: unknown) {
  return query as { limit: string };
}
