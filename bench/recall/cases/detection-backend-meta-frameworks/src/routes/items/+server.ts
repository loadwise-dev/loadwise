// A SvelteKit endpoint: `url` and `request` come from the request event, `locals` from the server.
import { json } from '@sveltejs/kit';

const items: string[] = [];

export const GET = ({ url }) => json(items.slice(0, Number(url.searchParams.get('limit')))); // expect: request-number-unvalidated

export async function POST({ locals }) {
  return json(items.slice(0, Number(locals.pageSize))); // clean: request-number-unvalidated
}
