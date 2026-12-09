// Angular todo lists. The positive tracks editable rows by $index; the negatives track by id, loop over
// a literal list, or render rows with plain text only.
import { Component } from '@angular/core';

@Component({
  selector: 'app-todo-list',
  // expect-next: angular-track-by-index
  template: '@for (todo of todos; track $index) { <input [(ngModel)]="todo.title" /> }',
})
export class TodoListComponent {
  todos: { id: string; title: string }[] = [];
}

@Component({
  selector: 'app-tracked-todo-list',
  // clean-next: angular-track-by-index
  template: '@for (todo of todos; track todo.id) { <input [(ngModel)]="todo.title" /> }',
})
export class TrackedTodoListComponent {
  todos: { id: string; title: string }[] = [];
}

@Component({
  selector: 'app-tabs',
  // clean-next: angular-track-by-index
  template: "@for (tab of ['open', 'done']; track $index) { <input [name]=\"tab\" /> }",
})
export class TabsComponent {}

@Component({
  selector: 'app-todo-titles',
  // clean-next: angular-track-by-index
  template: '@for (todo of todos; track $index) { <li>{{ todo.title }}</li> }',
})
export class TodoTitlesComponent {
  todos: { id: string; title: string }[] = [];
}
