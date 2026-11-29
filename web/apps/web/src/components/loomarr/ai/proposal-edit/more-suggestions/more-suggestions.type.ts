import type { ProposalItem } from "@loomarr/api/models/proposalItem";
import type { ReactNode } from "react";
import type { Keyed } from "../pick-model";
import type { ProposalEditProps } from "../proposal-edit.type";

type MoreSuggestionsProps = {
  suggestions: Keyed[];
  editable: boolean;
  disabled?: boolean;
  findingMore: boolean;
  episodeSelectionPreview?: ProposalEditProps["episodeSelectionPreview"];
  renderFeedback?: (item: ProposalItem) => ReactNode;
  onAdd: (pick: Keyed) => void;
  onFindMore?: () => void;
};

export type { MoreSuggestionsProps };
