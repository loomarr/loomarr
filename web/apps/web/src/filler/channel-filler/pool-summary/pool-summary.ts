import type { CoverageDTO } from "@loomarr/api/models/coverageDTO";

// The one-line summary of what this channel's pool is limited to, from the coverage the backend
// computed: its location boundary and how many commercials fit. Undefined until coverage loads.
const poolSummary = (
  coverage: CoverageDTO | undefined,
  placeLabel: string | undefined,
): string | undefined => {
  if (!coverage) return undefined;
  const { country } = coverage.geography;
  const fits = `${coverage.total} ${coverage.total === 1 ? "fits" : "fit"} this channel`;
  if (!country) return fits;
  return `${placeLabel ?? country} commercials only · ${fits}`;
};

export { poolSummary };
