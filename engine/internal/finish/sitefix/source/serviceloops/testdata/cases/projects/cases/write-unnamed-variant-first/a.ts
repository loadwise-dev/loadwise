import { Repository } from 'typeorm';
export class UserService {
  async addUser(name: string) {
    await this.users.insert({ name });
  }

  async 'add-all'(list: string[]) {
    await this.users.insert(list.map((name) => ({ name })));
  }

  async addAll(list: string[]) {
    await this.users.insert(list.map((name) => ({ name })));
  }

  async run(names: string[]) {
    for (const name of names) await this.addUser(name);
  }
}
