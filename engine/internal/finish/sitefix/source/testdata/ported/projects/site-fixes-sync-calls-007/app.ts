declare const require: (name: 'bcryptjs') => typeof import('bcryptjs');
const { compareSync } = require('bcryptjs');
export async function login(password: string, stored: string) {
  return compareSync(password, stored);
}