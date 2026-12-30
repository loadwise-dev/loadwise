export function RegistrationActions({ subscribed, preview }: { subscribed: boolean; preview: () => void }) {
  return (
    <section>
      {/* expect-next: a11y-aria-role-missing-checked */}
      <div role="switch checkbox">Workshop alerts</div>
      {/* clean-next: a11y-aria-role-missing-checked */}
      <div role="switch checkbox" aria-checked={subscribed}>
        Registration alerts
      </div>
      {/* clean-next: a11y-aria-role-missing-checked */}
      <input type="checkbox" role="switch" aria-label="Travel alerts" />
      <form>
        {/* expect-next: a11y-button-missing-type */}
        <button onClick={preview}>Preview</button>
        {/* clean-next: a11y-button-missing-type */}
        <button type="button" onClick={preview}>
          Preview receipt
        </button>
      </form>
      <a href="/workshop">
        {/* expect-next: a11y-nested-interactive */}
        <button type="button">Workshop</button>
      </a>
      <a href="/receipt">
        {/* clean-next: a11y-nested-interactive */}
        <span>Receipt</span>
      </a>
      {/* expect-next: a11y-placeholder-link-action */}
      <a onClick={preview}>Show preview</a>
      {/* clean-next: a11y-placeholder-link-action */}
      <a href="/preview" onClick={preview}>
        Open preview
      </a>
    </section>
  );
}
