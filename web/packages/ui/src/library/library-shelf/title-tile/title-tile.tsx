import { StatusDot, Surface, Text, useReducedMotionPreference, VisuallyHidden } from "@loomarr/design-system";
import { cloneElement, type ReactElement, type ReactNode, useState } from "react";
import { Pressable, View } from "react-native";

import { LibraryPoster, Stack } from "../../library-poster";
import type { LibraryShelfTitle } from "../library-shelf.type";

const subtitle = (title: LibraryShelfTitle) => {
  const kind = title.homeVideo
    ? "Home video"
    : title.unidentified
      ? "Not identified yet"
      : title.kind === "series"
        ? "Show"
        : "Movie";
  return title.year ? `${title.year} · ${kind}` : kind;
};

// A poster grows a little under the pointer, so a household sees it opens (the maintainer's call,
// 2026-11-21: an exception to #2789's motion rule, for the Library's posters only). It grows over
// the base interaction time and not at all with reduced motion.
const HOVER_SCALE = 1.04;
const HOVER_MS = 200;

// The box that grows. It reads the motion preference itself, which arrives just after the first
// draw: the answer redraws this one box, not the poster and words of every card on the wall.
const Grow = ({ hovered, children }: { hovered: boolean; children: ReactNode }) => {
  const reduced = useReducedMotionPreference();
  const grow =
    reduced === false
      ? {
          transform: [{ scale: hovered ? HOVER_SCALE : 1 }],
          transitionDuration: `${HOVER_MS}ms`,
          transitionProperty: "transform",
          transitionTimingFunction: "ease-out",
        }
      : {};
  return <View style={grow as object}>{children}</View>;
};

// The link the card is drawn on keeps its own semantics and navigation; it only takes the card's
// layout, focus and hover. The focus look is the card's amber border, so the browser's own outline
// never shows. Forced colours repaint borders alike, focused or not, but turn a transparent
// outline visible, so a focused card draws one.
const linkCard = (
  link: ReactElement<Record<string, unknown>>,
  focused: boolean,
  handlers: Record<"onBlur" | "onFocus" | "onMouseEnter" | "onMouseLeave", () => void>,
  children: ReactNode,
) =>
  cloneElement(
    link,
    {
      ...handlers,
      style: {
        color: "inherit",
        display: "block",
        minWidth: 0,
        outline: focused ? "2px solid transparent" : "none",
        textDecoration: "none",
        width: "100%",
      },
    },
    children,
  );

const Tile = ({
  title,
  onOpen,
  link,
}: {
  title: LibraryShelfTitle;
  onOpen: () => void;
  link?: ReactElement<Record<string, unknown>>;
}) => {
  const [focused, setFocused] = useState(false);
  const [hovered, setHovered] = useState(false);
  // ⚠ The card is named by what it shows (the dot, the title, its year and kind or Getting
  // ready), not a label of its own: a label that leaves out visible words fails WCAG 2.5.3, and
  // voice control users say what they see.
  const card = (
    <Stack gap="inline">
      <Grow hovered={hovered}>
        <Surface
          backgroundColor="transparent"
          borderColor={focused ? "actionFocus" : "transparent"}
          borderRadius="control"
          borderWidth={2}
        >
          {/* A title getting ready is dimmed, and its caption says so: a word on the poster
              doesn't fit a three-across phone grid. */}
          <LibraryPoster
            art={title.poster}
            dim={!title.ready}
            homeVideo={title.homeVideo}
            kind={title.kind}
            name={title.name}
            year={title.year}
          >
            {title.ready && (title.attention || title.unidentified) ? (
              // A dot, not a badge, for the same reason.
              <Surface
                backgroundColor="surfaceCanvas"
                borderRadius="round"
                borderWidth={0}
                padding={6}
                position="absolute"
                right={8}
                top={8}
              >
                <StatusDot label="Needs a look" tone="warn" />
              </Surface>
            ) : null}
          </LibraryPoster>
        </Surface>
      </Grow>
      <Stack flexShrink={1} gap={2} minHeight={56} minWidth={0}>
        {/* A drawn cover shows the title, so its caption doesn't repeat it. The cover is
            hidden from assistive tech, so the caption still says it, unseen, and the card's name
            keeps it. */}
        {title.poster ? (
          // Left-aligned: a button card centres its text.
          <Text numberOfLines={2} textAlign="left" textRole="label">
            {title.name}
          </Text>
        ) : (
          <VisuallyHidden>
            <Text textRole="label">{title.name}</Text>
          </VisuallyHidden>
        )}
        <Text textAlign="left" textRole="compact" tone="secondary">
          {title.ready ? subtitle(title) : "Getting ready"}
        </Text>
      </Stack>
    </Stack>
  );
  if (link) {
    return linkCard(
      link,
      focused,
      {
        onBlur: () => setFocused(false),
        onFocus: () => setFocused(true),
        onMouseEnter: () => setHovered(true),
        onMouseLeave: () => setHovered(false),
      },
      card,
    );
  }
  return (
    <Pressable
      accessibilityRole="button"
      onBlur={() => setFocused(false)}
      onFocus={() => setFocused(true)}
      onHoverIn={() => setHovered(true)}
      onHoverOut={() => setHovered(false)}
      onPress={onOpen}
      style={{
        minWidth: 0,
        outlineColor: "transparent",
        outlineStyle: focused ? "solid" : ("none" as never),
        outlineWidth: focused ? 2 : 0,
        width: "100%",
      }}
    >
      {card}
    </Pressable>
  );
};

export { Tile };
