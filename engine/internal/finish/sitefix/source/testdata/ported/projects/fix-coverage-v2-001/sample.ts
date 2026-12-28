import { DestroyRef } from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
class C { static sharedRef: DestroyRef = root.get(DestroyRef); constructor(private readonly destroyRef: DestroyRef) {} ngOnInit() { src$.subscribe(() => {}); } }
