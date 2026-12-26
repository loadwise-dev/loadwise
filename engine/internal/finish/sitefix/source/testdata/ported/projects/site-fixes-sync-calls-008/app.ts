import bcryptjs from 'bcryptjs';
export async function register(password: string) {
  return bcryptjs.hashSync(password, 10);
}