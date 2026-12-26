export function format(request: Request) {
  return request.url.trim().toLowerCase();
}
const state = settings.locale;