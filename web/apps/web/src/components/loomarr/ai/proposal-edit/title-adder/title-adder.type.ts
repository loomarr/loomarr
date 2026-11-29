import type { SearchCandidate } from "@loomarr/api/models/searchCandidate";

type TitleAdderProps = {
  editable: boolean;
  disabled?: boolean;
  // Titles already on the channel or on offer, which search leaves out.
  existingKeys: Set<string>;
  onAdd: (candidate: SearchCandidate) => void;
};

export type { TitleAdderProps };
