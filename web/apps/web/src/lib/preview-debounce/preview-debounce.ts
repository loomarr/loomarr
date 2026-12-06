// How long a channel-page draft settles before its preview request goes out. Every draft preview on
// the channel page (rules, the cycle, filler) shares it, so editing rules and editing filler settle
// on one rhythm and feel like one application.
const PREVIEW_DEBOUNCE_MS = 300;

// Runs `run` once the draft has settled for PREVIEW_DEBOUNCE_MS, and returns the cancel. An effect
// returns that cancel as its cleanup, so a draft that changes again inside the window sends nothing.
const afterPreviewSettles = (run: () => void): (() => void) => {
  const timer = setTimeout(run, PREVIEW_DEBOUNCE_MS);
  return () => clearTimeout(timer);
};

export { afterPreviewSettles, PREVIEW_DEBOUNCE_MS };
