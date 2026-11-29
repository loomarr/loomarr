type ApprovalFooterProps = {
  actionable: boolean;
  selectedCount: number;
  selectedMissing: number;
  selfService: boolean;
  disabled: boolean;
  onApprove?: () => void;
  onDeny?: (reason?: string) => void;
};

export type { ApprovalFooterProps };
