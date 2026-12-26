export function format(request: Request) {
  return request.url.trim().toLowerCase();
}
