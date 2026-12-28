interface CookieOptions { age: number; secure: boolean; sameSite: string; domain?: string }
export const settings = { domain: '', secure: false };
export const getAccessOptions = (expiry: string): CookieOptions => {
  const domain = settings.domain;
  const age = parseInt(expiry, 10) * 1000;
  const secure = !!domain || settings.secure;
  return { secure, sameSite: secure ? 'none' : 'lax', age, ...(domain ? { domain } : {}) };
};
export const getRefreshOptions = (expiry: string): CookieOptions => {
  const domain = settings.domain;
  const age = parseInt(expiry, 10) * 1000;
  const secure = !!domain || settings.secure;
  return { secure, sameSite: secure ? 'none' : 'lax', age, ...(domain ? { domain } : {}) };
};
const getOptions = 1;
const getAccessOptionsImplementation = 2;