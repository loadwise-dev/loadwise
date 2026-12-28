import type { Finding } from '../../types.js';

// The engine writes the same reason (finish/sitefix and checkrun/standalone_fix.go).
const controlledAutoplayReview = 'Playback controls are present. Review whether the media should start by itself.';

function isControlledAutoplayReview({ ruleId, contextualReason }: Finding): boolean {
  return ruleId === 'a11y-media-autoplay' && contextualReason === controlledAutoplayReview;
}

export { controlledAutoplayReview, isControlledAutoplayReview };
