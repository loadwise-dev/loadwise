function format(request: Request) {
  return request.url.trim().toLowerCase();
}
export const label = format(new Request("https://example.org"));
