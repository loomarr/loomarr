import type { PodEntryDTO } from "@loomarr/api/models/podEntryDTO";
import type { PodPoolDTO } from "@loomarr/api/models/podPoolDTO";

type BreakPreviewCardProps = {
  preview: PodPoolDTO | undefined;
  isPreviewing: boolean;
  hasError: boolean;
  onPreviewClip: (clip: PodEntryDTO) => void;
};

export type { BreakPreviewCardProps };
