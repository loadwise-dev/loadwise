import { Repository } from 'typeorm';
@Entity()
export class User {
}
/** @type {Repository<User>} */
const users = makeRepository();
export async function rename(id, name) {
  const user = await users.findOneBy({ id });
  if (!user) throw new Error('missing');
  user.name = name;
  await users.save(user);
}
