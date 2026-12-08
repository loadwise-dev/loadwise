// Solid site header. The positive navigates to a public page only from a click handler; the negatives go
// back in history, do other work first, or already render a link.
import { useNavigate } from '@solidjs/router';

declare function track(event: string): void;

export function SiteNav() {
  const navigate = useNavigate();
  return (
    <nav>
      <span onClick={() => navigate('/pricing')}>Pricing</span> {/* expect: frontend-navigation-without-link */}
      <a href="/docs">Docs</a>
      <button onClick={() => navigate(-1)}>Back</button> {/* clean: frontend-navigation-without-link */}
      <button
        // clean-next: frontend-navigation-without-link
        onClick={() => {
          track('signup');
          navigate('/signup');
        }}
      >
        Sign up
      </button>
      <a onClick={() => navigate('/blog')}>Blog</a> {/* clean: frontend-navigation-without-link */}
    </nav>
  );
}
