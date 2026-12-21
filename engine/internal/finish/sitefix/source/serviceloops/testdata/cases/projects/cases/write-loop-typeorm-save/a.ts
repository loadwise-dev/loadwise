import { Repository } from 'typeorm';
export class UserService {
  async addUser(name: string, team: Team) {
    const row = this.users.create({ name, team });
    await this.users.save(row);
  }

  async run(names: string[], team: Team) {
    for (const name of names) {
      await this.addUser(name, team);
    }
  }
}
