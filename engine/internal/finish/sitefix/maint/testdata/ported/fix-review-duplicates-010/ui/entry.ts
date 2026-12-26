import { type Options } from '../api/shared';
function format(request: Request) {
  return request.url.trim().toLowerCase();
}
export const label = format(new Request("https://example.org"));
