import { User } from './user';
@Entity()
export class Other extends User {
  @Column() name!: string;
}
