import { Column, Entity } from 'typeorm';

import { Index } from './mine';
@Entity('students')
export class Student {
  @Column()
  gradeLevel!: number;

  @Column()
  enrolledAt!: Date;
}
