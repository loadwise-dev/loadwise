// The app's route table: most pages set a title, pricing forgot one.
import { Routes } from '@angular/router';
import { AccountComponent, DocsLayoutComponent, GuideComponent, HomeComponent, PricingComponent } from './pages';

export const routes: Routes = [
  { path: '', component: HomeComponent, title: 'Home' }, // clean: angular-route-missing-title
  { path: 'pricing', component: PricingComponent }, // expect: angular-route-missing-title
  {
    path: 'docs',
    component: DocsLayoutComponent,
    title: 'Docs',
    children: [{ path: 'guide', component: GuideComponent }], // clean: angular-route-missing-title
  },
  { path: 'account', component: AccountComponent }, // clean: angular-route-missing-title
  { path: 'plans', redirectTo: 'pricing' },
];
