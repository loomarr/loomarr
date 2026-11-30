import type { GuideLayout, GuideSelection } from "@loomarr/core/guide";
import type { GuideCompact } from "@loomarr/ui/guide";
import type { ComponentProps } from "react";

interface GuideBodyProps {
  isAdmin: boolean;
  isEmpty: boolean;
  // The next window is loading and the layout on screen is the previous one.
  isPlaceholderData: boolean;
  layout: GuideLayout | undefined;
  nowNextView: boolean;
  phoneWidth: boolean;
  nowMs: number;
  myChannels: ComponentProps<typeof GuideCompact>["myChannels"];
  selected: GuideSelection | undefined;
  onSelect: (selection: GuideSelection) => void;
  focusRequest: number;
}

export type { GuideBodyProps };
