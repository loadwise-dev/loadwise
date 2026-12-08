// h3 app route that reads the request URL through a namespace import.
import * as h3 from 'h3';

export const preview = h3.defineEventHandler(async (event) => {
  const url = h3.getRequestURL(event);
  const page = await fetch(String(url.searchParams.get('page'))); // expect: ssrf-request-url
  const status = await fetch(`${url.origin}/status`); // clean: ssrf-request-url
  return { page: await page.text(), status: status.status };
});
