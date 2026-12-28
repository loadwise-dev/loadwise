import { Repository } from 'typeorm';
@Entity()
export class User {
  @Column() name!: string;
}
export async function rename(users: Repository<User>, id: number, name: string) {
  const user = await users.findOneBy({ id });
  if (!user) throw new Error('missing');
  user.visits += 1;
  user.name = name;
  await users.save(user);
}
