import { Repository } from 'typeorm';
@Entity()
export class User {
}
const users = dataSource.getRepository(User);
export async function rename(id, name) {
  /** @type {User | null} */
  const user = await users.findOneBy({ id });
  if (!user) throw new Error('missing');
  user.name = name;
  await users.save(user);
}
