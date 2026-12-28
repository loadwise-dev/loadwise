import { DestroyRef as AngularDestroyRef } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
class DestroyRef {}
class C { unrelated: DestroyRef = new DestroyRef(); constructor(private readonly destroyRef: AngularDestroyRef) {} ngOnInit() { src$.subscribe(() => {}); } }
