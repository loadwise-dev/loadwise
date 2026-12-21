import { Component, DestroyRef, inject } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import { Observable, map } from 'rxjs';

@Component({
  selector: 'app-items',
  template: `<div *ngFor="let item of items" [id]="item.id">{{ item.name }}</div>`,
})
export class ItemsComponent {
  items: readonly { id: string; name: string }[] = [];
  private destroyRef = inject(DestroyRef);

  load(source$: Observable<number>) {
    source$.pipe(map((n) => n + 1)).subscribe((n) => console.log(n));
  }

  constructor(init$: Observable<string>) {
    init$.subscribe((s) => console.log(s));
  }
}
