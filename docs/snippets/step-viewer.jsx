export const StepViewer = ({ steps }) => {
  const [index, setIndex] = useState(0);
  const step = steps[index];
  const lastIndex = steps.length - 1;
  const goTo = (target) => setIndex(Math.min(lastIndex, Math.max(0, target)));
  const onKeyDown = (event) => {
    if (event.key === 'ArrowLeft') goTo(index - 1);
    if (event.key === 'ArrowRight') goTo(index + 1);
  };
  const buttonClass =
    'px-3 py-1 rounded-lg border border-zinc-950/20 dark:border-white/20 text-sm disabled:opacity-40 disabled:cursor-not-allowed focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500';

  return (
    <div
      role="group"
      aria-label="Step viewer"
      tabIndex={0}
      onKeyDown={onKeyDown}
      className="not-prose my-6 p-3 rounded-xl border border-zinc-950/10 dark:border-white/10 focus-visible:outline focus-visible:outline-2 focus-visible:outline-blue-500"
    >
      <img
        src={step.image}
        alt={step.alt}
        width={1200}
        height={680}
        style={{ width: '100%', height: 'auto', aspectRatio: '1200 / 680' }}
      />
      <p aria-live="polite" className="mt-2 text-sm text-zinc-950/70 dark:text-white/70">
        Step {index + 1} of {steps.length}: {step.title}
      </p>
      <div className="flex gap-2">
        <button
          type="button"
          className={buttonClass}
          onClick={() => goTo(index - 1)}
          disabled={index === 0}
          aria-label="Previous step"
        >
          Previous
        </button>
        <button
          type="button"
          className={buttonClass}
          onClick={() => goTo(index + 1)}
          disabled={index === lastIndex}
          aria-label="Next step"
        >
          Next
        </button>
      </div>
    </div>
  );
};
