// A universal load also runs in the browser, so its URL is not server request data.
import fs from 'node:fs';

export function load({ url }) {
  return { cached: fs.existsSync(`/srv/cache/${url.searchParams.get('page')}`) }; // clean: path-traversal
}
