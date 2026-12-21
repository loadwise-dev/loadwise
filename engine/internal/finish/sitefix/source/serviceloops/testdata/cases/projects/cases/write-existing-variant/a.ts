import { Repository } from 'typeorm';
export class UserService {
  async addUser(name: string) {
    await this.users.insert({ name });
  }

  async addAll(list: string[]) {
    if (!list.length) return;
    await this.users.insert(list.map((entry) => ({ name: entry })));
  }

  async run(names: string[]) {
    for (const name of names) await this.addUser(name);
  }
}
