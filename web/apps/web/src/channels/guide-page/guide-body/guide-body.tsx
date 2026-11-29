import {
  type GuideAiringLayout,
  type GuideChannelLayout,
  type GuideNavigationDirection,
  moveGuideSelection,
} from "@loomarr/core/guide";
import { Stack } from "@loomarr/design-system";
import {
  GuideCompact,
  type GuideFilter,
  GuideGrid,
  GuideNowNext,
  GuideProgrammeDetail,
} from "@loomarr/ui/guide";
import { useNavigate } from "@tanstack/react-router";
import { useCallback, useState } from "react";
import { EmptyState } from "@/components/loomarr/feedback/empty-state";
import { ServedImage } from "@/components/loomarr/served-image";
import { ChannelRowMenu } from "../../channel-row-menu";
import type { GuideBodyProps } from "./guide-body.type";

// The programme card's art: the shared ServedImage (ThumbHash placeholder, sized sources),
// contained rather than cropped so it still identifies what will air.
const renderArtwork = (airing: GuideAiringLayout) =>
  airing.source.thumbImage ? (
    <ServedImage image={airing.source.thumbImage} alt="" sizes="360px" fit="contain" />
  ) : airing.source.thumbUrl ? (
    <img
      src={airing.source.thumbUrl}
      alt=""
      style={{ height: "100%", objectFit: "contain", width: "100%" }}
    />
  ) : undefined;

// Everything under the Guide's header and toolbar: Dead air, or the list or grid for this width.
const GuideBody = ({
  isAdmin,
  isEmpty,
  isPlaceholderData,
  layout,
  nowNextView,
  phoneWidth,
  nowMs,
  myChannels,
  selected,
  onSelect,
  focusRequest,
}: GuideBodyProps) => {
  const navigate = useNavigate();
  const [filter, setFilter] = useState<GuideFilter>("all");
  const onMove = useCallback(
    (direction: GuideNavigationDirection) => {
      if (!layout || !selected) return undefined;
      const moved = moveGuideSelection(layout, selected, direction);
      if (!moved.boundary) onSelect(moved.selection);
      return moved;
    },
    [layout, selected, onSelect],
  );
  // A guide row or block tunes its channel (#2088): the channel page itself opens on Info, not Watch.
  const onOpenChannel = useCallback(
    (id: string) => void navigate({ to: "/watch/$id", params: { id } }),
    [navigate],
  );
  // A channel's name opens its page, where the row menu's other actions are one step away (#2745).
  const onOpenChannelInfo = useCallback(
    (id: string) => void navigate({ to: "/channels/$id", params: { id } }),
    [navigate],
  );
  const renderRowMenu = useCallback(
    (ch: GuideChannelLayout["source"]) => (
      <ChannelRowMenu channel={{ id: ch.channelId, name: ch.name, status: ch.status }} />
    ),
    [],
  );

  return isEmpty ? (
    // No channels yet is a real, expected state on a fresh install — not an error. The
    // one next action (§6) goes to the same request page the header links to, worded for
    // who is asking.
    //
    // ⚠ The LABEL matches the header's exactly, and the panel it opens is titled the same:
    // one action, one name, never a second wording such as "Describe your first channel".
    // ⚠ No static behind it (#2789): snow is for entry moments only (login, the wizard
    // and the player's tune-in), so a resting page stays still.
    //
    // No scanline sweeps over the bars either: to register on a small element it has to be
    // scaled up and brightened, at which point it dominates a surface whose whole job is to
    // stay calm and point at one button. A sweep is an attention-grabber, and "Dead air" is a
    // RESTING state.
    <Stack align="center" flexBasis="0%" flexGrow={1} flexShrink={1} justify="center" padding={40}>
      <EmptyState
        // The state family's own static colour bars lead the panel (#2783): a test card is
        // what a set showed when nothing was broadcasting. Still, like the page around it.
        title="Dead air"
        description="No channels yet. Describe the channel you want and Loomarr builds the lineup."
        action={{
          label: isAdmin ? "Add a channel" : "Request a channel",
          onClick: () => void navigate({ to: "/requests/new" }),
        }}
      />
    </Stack>
  ) : (
    // Desktop browsing uses the full available width with contextual previews.
    <Stack direction="row" flexBasis="0%" flexGrow={1} flexShrink={1} minHeight={0} position="relative">
      {/* The next window is still loading and the grid below is the PREVIOUS one. An
          overlaid hairline, not a toolbar addition, so the chrome never shifts. */}
      {isPlaceholderData && (
        <Stack
          aria-label="Loading guide"
          data-pulse="loading"
          height={2}
          left={0}
          pointerEvents="none"
          position="absolute"
          right={0}
          role="status"
          style={{ backgroundColor: "var(--color-signal)" }}
          top={0}
          zIndex={30}
        />
      )}
      {layout && nowNextView ? (
        // The guide opens on the Now/Next list (#2766, #2787, the Direction mock): one row per
        // channel, no time grid, favourites first. A row tunes its channel, a long-press or its ⋯
        // opens the channel's info, and the full grid is one tap away.
        <GuideNowNext
          favouriteIds={myChannels?.favouriteIds}
          layout={layout}
          nowMs={nowMs}
          onOpenChannelInfo={onOpenChannelInfo}
          onWatch={onOpenChannel}
          wide={!phoneWidth}
        />
      ) : layout && phoneWidth ? (
        // The phone's Full grid view: the native compact grid (#1785, mocks 5d/5f, decision N6): the number
        // column, the filter chips, and the tapped programme docked with Watch.
        <GuideCompact
          layout={layout}
          nowMs={nowMs}
          myChannels={myChannels}
          filter={filter}
          onFilterChange={setFilter}
          selection={selected}
          onSelect={onSelect}
          onWatch={onOpenChannel}
          renderArtwork={renderArtwork}
        />
      ) : layout ? (
        <GuideGrid
          focusRequest={focusRequest}
          layout={layout}
          nowMs={nowMs}
          onMove={onMove}
          onOpenChannel={onOpenChannel}
          onOpenChannelInfo={onOpenChannelInfo}
          onSelect={onSelect}
          renderRowMenu={renderRowMenu}
          selection={selected}
          renderPreview={(previewSelection) => (
            <GuideProgrammeDetail
              focused={false}
              layout={layout}
              renderArtwork={renderArtwork}
              selection={previewSelection}
            />
          )}
        />
      ) : null}
    </Stack>
  );
};

export { GuideBody };
