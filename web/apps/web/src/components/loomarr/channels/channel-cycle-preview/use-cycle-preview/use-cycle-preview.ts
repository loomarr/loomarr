import * as channelsApi from "@loomarr/api/endpoints/channels";
import type { ChannelPolicy } from "@loomarr/api/models/channelPolicy";
import { unwrap } from "@loomarr/api/unwrap";
import { useEffect } from "react";

// Matches use-channel-filler-draft's debounce: the two draft previews on this page should
// settle on the same rhythm, or editing filler and editing rules feel like different apps.
const PREVIEW_DEBOUNCE_MS = 300;

// The cycle at `at` ("" = now): the saved schedule, or the draft's when one is being edited.
const useCyclePreview = (channelId: string, at: string, draftPolicy: ChannelPolicy | undefined) => {
  // ⚠ **The draft REPLACES the saved preview while editing, rather than sitting beside it.**
  // Two panes would make the reader diff them; one pane that always answers "what would air
  // if I applied what I am looking at" is the question an author actually has. The saved
  // schedule is still one Apply-or-discard away, and the panel's badge says which is on screen.
  const saved = channelsApi.usePreviewChannelCycle(channelId, at ? { at } : undefined, {
    query: { enabled: !draftPolicy },
  });
  const draft = channelsApi.usePreviewChannelProgramming();

  // Debounced re-preview whenever the canonical draft settles — the same shape
  // use-channel-filler-draft uses for the filler sandbox, deliberately, rather than a second
  // hand-rolled debounce that could drift from it. Keying on the SERIALIZED policy means a
  // parent re-render, or editing a field back to its old value, does not re-POST.
  const draftKey = draftPolicy ? JSON.stringify(draftPolicy) : "";
  // biome-ignore lint/correctness/useExhaustiveDependencies: draftKey + at ARE the dependencies
  useEffect(() => {
    if (!draftKey) return;
    const t = setTimeout(() => {
      draft.mutate({
        id: channelId,
        params: at ? { at } : undefined,
        data: { policy: JSON.parse(draftKey) as ChannelPolicy },
      });
    }, PREVIEW_DEBOUNCE_MS);
    return () => clearTimeout(t);
  }, [channelId, draftKey, at]);

  // One source, chosen once: consumers read `body`, `isLoading` and `error` and never ask
  // which endpoint produced them.
  const active = draftPolicy ? draft : saved;

  return {
    body: unwrap(active.data),
    isLoading: draftPolicy ? draft.isPending : saved.isLoading,
    error: active.error,
    // ⚠ Retry differs by source: the saved preview is a QUERY (refetch), the draft is a
    // MUTATION (re-POST the current draft). Calling refetch on the mutation would be a
    // runtime TypeError, so the branch is explicit rather than clever.
    retry: () =>
      draftPolicy
        ? draft.mutate({
            id: channelId,
            params: at ? { at } : undefined,
            data: { policy: draftPolicy },
          })
        : void saved.refetch(),
  };
};

export { useCyclePreview };
