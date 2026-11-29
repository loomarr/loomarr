import type { PodEntryDTO } from "@loomarr/api/models/podEntryDTO";

type ClipPreviewDialogProps = {
  clip: PodEntryDTO | undefined;
  onClose: () => void;
};

export type { ClipPreviewDialogProps };
