@Component({ template: `<input #trackListItem2><li *ngFor="let item of items" [id]="item.kind"></li>` })
class Widget {
  items: { kind: string }[] = [];
  'trackListItem' = 0;
  ['trackListItem3'] = 1;
}