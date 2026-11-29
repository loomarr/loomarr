import type { DiagnosticsSearch } from "../../diagnostics-page";

type ProcessFiltersProps = {
  filters: DiagnosticsSearch;
  onChange: (filters: DiagnosticsSearch) => void;
};

export type { ProcessFiltersProps };
