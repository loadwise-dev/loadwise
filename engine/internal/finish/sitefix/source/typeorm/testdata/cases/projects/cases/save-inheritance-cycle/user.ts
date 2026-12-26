import { Other } from './other';
@Entity()
export class User extends Other {
  @Column() name!: string;
}
