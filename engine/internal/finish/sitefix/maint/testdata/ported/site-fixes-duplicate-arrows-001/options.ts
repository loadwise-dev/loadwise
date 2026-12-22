interface CookieOptions { age: number; secure: boolean; sameSite: string; domain?: string }
export const settings = { domain: '', secure: false };
// Loadwise duplicate-implementation: The duplicates share one implementation,
// so a change is made once.
export const getAccessOptions = (expiry: string): CookieOptions => getOptions(expiry);

function getOptions(expiry: string): CookieOptions {
  const domain = settings.domain;
  const age = parseInt(expiry, 10) * 1000;
  const secure = !!domain || settings.secure;
  return { secure, sameSite: secure ? 'none' : 'lax', age, ...(domain ? { domain } : {}) };
}
export const getRefreshOptions = (expiry: string): CookieOptions => getOptions(expiry);