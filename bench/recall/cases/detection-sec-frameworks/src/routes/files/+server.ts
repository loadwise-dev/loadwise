// SvelteKit download endpoint. Only the route file convention says the argument is the request event.
import fs from 'node:fs';

export async function GET({ url }) {
  return new Response(fs.readFileSync(`/srv/uploads/${url.searchParams.get('name')}`)); // expect: path-traversal
}
