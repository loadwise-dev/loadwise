import { DestroyRef } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
class C { constructor(private readonly destroyRef: DestroyRef) {} ngOnInit() { src$.pipe(map(Boolean)).subscribe(() => {}); } }
