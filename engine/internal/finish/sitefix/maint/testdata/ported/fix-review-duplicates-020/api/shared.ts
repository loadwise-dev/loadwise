export function format(request: Request) {
  return request.url.trim().toLowerCase();
}
const state = globalThis.state = 1;