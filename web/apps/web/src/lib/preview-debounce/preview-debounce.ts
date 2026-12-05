// How long a channel-page draft settles before its preview request goes out. It matches the filler
// sandbox's debounce deliberately: both drafts live on the channel page, and two different settle
// rhythms would make editing rules and editing filler feel like different applications.
const PREVIEW_DEBOUNCE_MS = 300;

export { PREVIEW_DEBOUNCE_MS };
