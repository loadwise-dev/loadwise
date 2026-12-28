import { Component } from '@angular/core';
@Component({ template: '<li *ngFor="let row of rows; index as i" [id]="row.uid">{{row.text}}</li>' })
export class Widget { readonly rows: readonly { readonly uid: string; text: string }[] = []; }