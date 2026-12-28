import { Repository } from 'typeorm';
export class UserService {
  async findUser(id: string) {
    return this.users.findOne({ where: { id }, select: ['id', NAME] });
  }

  async run(ids: string[]) {
    for (const id of ids) {
      const user = await this.findUser(id);
      use(user);
    }
  }
}
