import { hash } from 'bcryptjs';
import multer from 'multer';
import nunjucks from 'nunjucks';

export const upload = multer({ dest: '/tmp/uploads' });

export function configureViews() {
  return nunjucks.configure('views', { autoescape: false });
}

export async function hashPassword(password: string) {
  return hash(password, 12);
}
