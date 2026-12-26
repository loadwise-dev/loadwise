import { Base } from './base.js';
@Entity()
export class Person extends Base {
  @Column() name!: string;
}
