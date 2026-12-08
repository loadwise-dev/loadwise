// Preact site headers on preact-iso and preact-router. Positives navigate to a public page only from a
// click handler; the negatives go back, compute the target, or call a router this rule cannot see.
import { useLocation } from 'preact-iso';
import { route } from 'preact-router';

declare function nextPage(): string;

export function IsoNav() {
  const { route: go, back } = useLocation();
  const location = useLocation();
  return (
    <nav>
      <span onClick={() => go('/pricing')}>Pricing</span> {/* expect: frontend-navigation-without-link */}
      <span onClick={() => location.route('/about')}>About</span> {/* expect: frontend-navigation-without-link */}
      <button onClick={() => back()}>Back</button> {/* clean: frontend-navigation-without-link */}
      <button onClick={() => location.route(nextPage())}>Next</button> {/* clean: frontend-navigation-without-link */}
    </nav>
  );
}

export function RouterNav() {
  return (
    <nav>
      <span onClick={() => route('/blog')}>Blog</span> {/* expect: frontend-navigation-without-link */}
      <button onClick={() => route('https://status.example.com')}>Status</button>{' '}
      {/* clean: frontend-navigation-without-link */}
    </nav>
  );
}
