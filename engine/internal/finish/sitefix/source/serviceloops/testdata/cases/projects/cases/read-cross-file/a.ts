import { findUser } from './users.js';

export async function run(ids: string[]) {
  outer: for (const id of ids) {
    const user = await findUser(id);
    if (!user) continue outer;
    use(user);
  }
}
