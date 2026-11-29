import type { Intent } from "@loomarr/api/models/intent";

type BriefCardProps = {
  intent: Intent;
  // Whether the saved brief can be reopened for editing.
  canEdit: boolean;
  disabled: boolean;
  // Absent when the draft cannot be revised; the trimmed, non-empty new description otherwise.
  onSubmit?: (description: string) => void;
};

export type { BriefCardProps };
