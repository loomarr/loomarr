import type { ReactNode } from "react";
import type { Keyed } from "../pick-model";
import type { ProposalEditProps } from "../proposal-edit.type";

type PickRowProps = {
  last?: boolean;
  pick: Keyed;
  included: boolean;
  editable: boolean;
  disabled?: boolean;
  episodeSelectionPreview?: ProposalEditProps["episodeSelectionPreview"];
  feedback?: ReactNode;
  onToggle?: () => void;
  onAdd?: () => void;
};

export type { PickRowProps };
