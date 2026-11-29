import type { ApprovalEditDTO } from "@loomarr/api/models/approvalEditDTO";
import type { ProposalItem } from "@loomarr/api/models/proposalItem";
import { useState } from "react";

type Options = {
  // Whether the caller owns the pending delta; otherwise it is kept here.
  controlled: boolean;
  value: ApprovalEditDTO | undefined;
  onChange: ((edit: ApprovalEditDTO | undefined) => void) | undefined;
};

// The pending ApprovalEdit delta. An edit with nothing in it is `undefined`, never `{}`.
const useApprovalEdit = ({ controlled, value, onChange }: Options) => {
  const [localEdit, setLocalEdit] = useState<ApprovalEditDTO | undefined>(value);
  const currentEdit = controlled ? value : localEdit;
  const dropped = currentEdit?.drop ?? [];
  const added = currentEdit?.add ?? [];
  const note = currentEdit?.note ?? "";

  const reset = () => {
    if (!controlled) setLocalEdit(undefined);
    onChange?.(undefined);
  };

  const emit = (nextDropped: string[], nextAdded: ProposalItem[], nextNote: string) => {
    if (!onChange) return;
    if (nextDropped.length === 0 && nextAdded.length === 0 && nextNote === "") {
      reset();
      return;
    }
    const next = {
      ...(nextDropped.length > 0 ? { drop: nextDropped } : {}),
      ...(nextAdded.length > 0 ? { add: nextAdded } : {}),
      ...(nextNote !== "" ? { note: nextNote } : {}),
    };
    if (!controlled) setLocalEdit(next);
    onChange(next);
  };

  return { dropped, added, note, emit, reset };
};

export { useApprovalEdit };
