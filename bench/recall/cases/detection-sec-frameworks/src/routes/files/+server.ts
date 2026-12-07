// SvelteKit download endpoints. Only the route file convention says the argument is the request event.
import fs from 'node:fs';
import path from 'node:path';

export async function GET({ url }) {
  return new Response(fs.readFileSync(`/srv/uploads/${url.searchParams.get('name')}`)); // expect: path-traversal
}

export async function HEAD({ url }) {
  const name = path.basename(url.searchParams.get('name') ?? '');
  return new Response(null, { status: fs.existsSync(`/srv/uploads/${name}`) ? 200 : 404 }); // clean: path-traversal
}
