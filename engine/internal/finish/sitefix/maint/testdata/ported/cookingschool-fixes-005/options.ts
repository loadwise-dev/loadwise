export const settings = { domain: '' };
/** Options for getAccessTokenOptions. */
export const getAccessTokenOptions = (expiry: string): object => {
  const secure = !!settings.domain;
  return { secure, age: Number(expiry) };
};
/** Options for getRefreshTokenOptions. */
export const getRefreshTokenOptions = (expiry: string): object => {
  const secure = !!settings.domain;
  return { secure, age: Number(expiry) };
};
const getTokenOptions = 1;