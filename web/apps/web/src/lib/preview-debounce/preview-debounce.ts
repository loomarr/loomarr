// How long a channel-page draft settles before its preview request goes out. It matches the filler
// sandbox's debounce deliberately: both drafts live on the channel page, and two different settle
// rhythms would make editing rules and editing filler feel like different applications.
const PREVIEW_DEBOUNCE_MS = 300;

// Runs `run` once the draft has settled for PREVIEW_DEBOUNCE_MS, and returns the cancel. An effect
// returns that cancel as its cleanup, so a draft that changes again inside the window sends nothing.
const afterPreviewSettles = (run: () => void): (() => void) => {
  const timer = setTimeout(run, PREVIEW_DEBOUNCE_MS);
  return () => clearTimeout(timer);
};

export { afterPreviewSettles, PREVIEW_DEBOUNCE_MS };
