import type { CoverageDTO } from "@loomarr/api/models/coverageDTO";

type CoverageCardProps = {
  coverage: CoverageDTO | undefined;
  placeLabel: string | undefined;
  isLoading: boolean;
  hasError: boolean;
};

export type { CoverageCardProps };
