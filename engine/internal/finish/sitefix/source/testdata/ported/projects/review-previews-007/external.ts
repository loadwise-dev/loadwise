import { Component } from '@angular/core';
@Component({ templateUrl: './external.html' })
export class External { items: { id: number }[] = []; }
@Component({ templateUrl: './external.html' })
export class AnotherOwner { items: { id: number }[] = []; }