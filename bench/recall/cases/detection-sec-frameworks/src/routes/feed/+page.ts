// SvelteKit universal load: it also runs on the server during the first render, so its fetch can reach internal hosts.
export async function load({ url }) {
  const feedUrl = url.searchParams.get('feed');
  const feed = await fetch(String(feedUrl)); // expect: ssrf-request-url
  const items = await fetch(`${url.origin}/api/items`); // clean: ssrf-request-url
  return { feed: await feed.text(), items: await items.json() };
}
