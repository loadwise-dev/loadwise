

@Entity('students')
export class Student {
  @Column()
  gradeLevel!: number;

  @Column()
  enrolledAt!: Date;
}
