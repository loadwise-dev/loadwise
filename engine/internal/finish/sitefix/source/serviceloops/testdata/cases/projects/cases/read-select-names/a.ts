import { Repository } from 'typeorm';
export class UserService {
  async findUser(id: string): Promise<User | null> {
    return this.users.findOne({ where: { id }, select: ['name'] });
  }

  async run(ids: string[]) {
    for (const id of ids) {
      const user = await this.findUser(id);
      use(user);
    }
  }
}
