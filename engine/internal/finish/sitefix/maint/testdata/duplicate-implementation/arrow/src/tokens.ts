import { sign } from './sign';

export const getAccessTokenOptions = (user: string, ttl: number): string => {
  const value = sign(user);
  return value + ttl;
};

export const getRefreshTokenOptions = (user: string, ttl: number): string => {
  const value = sign(user);
  return value + ttl;
};
