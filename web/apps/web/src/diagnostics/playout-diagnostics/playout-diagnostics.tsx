import { Card, Stack, Text } from "@loomarr/design-system";
import { ErrorState } from "@/components/loomarr/feedback/error-state";
import type { DiagnosticsSearch } from "../diagnostics-page";
import { DiagnosticsPager } from "../diagnostics-pager";
import { DiagnosticsSplitPane } from "../diagnostics-split-pane";
import { ProcessDetail } from "./process-detail";
import { ProcessFilters } from "./process-filters";
import { ProcessList } from "./process-list";
import { useProcessRuns } from "./use-process-runs";
import { useProcessVirtualizer } from "./use-process-virtualizer";

const PlayoutDiagnostics = ({
  filters,
  onFiltersChange,
  onOpenChannel,
}: {
  filters: DiagnosticsSearch;
  onFiltersChange: (filters: DiagnosticsSearch) => void;
  onOpenChannel?: (id: string) => void;
}) => {
  const { query, runs, page, canGoNewer, canGoOlder, newer, older, firstPage } = useProcessRuns(filters);
  // Stays above the loading, empty and error branches, or a reload loses the list's scroll position.
  const list = useProcessVirtualizer(runs);
  const selected =
    runs.find((run) => run.id === filters.processId) ?? (filters.processId ? undefined : runs[0]);
  const update = (next: DiagnosticsSearch) => {
    firstPage();
    onFiltersChange(next);
  };
  return (
    <Stack aria-labelledby="media-processes-title" gap="4" render="section">
      <Stack align="start" direction="row" gap="inline" justify="between" wrap>
        <div>
          <Text as="h2" id="media-processes-title" textRole="headline">
            Media processes
          </Text>
          <Text as="p" textRole="compact" tone="secondary">
            FFmpeg and streaming activity connected to the logs you are investigating.
          </Text>
        </div>
      </Stack>
      <ProcessFilters filters={filters} onChange={update} />
      <DiagnosticsPager
        label="Media process pages"
        page={page}
        itemLabel="processes"
        canGoNewer={canGoNewer}
        canGoOlder={canGoOlder}
        onNewer={newer}
        onOlder={older}
      />
      {query.isError ? (
        <ErrorState error={query.error} onRetry={() => query.refetch()} />
      ) : query.isPending ? (
        <Card paddingHorizontal={16} paddingVertical={32}>
          <Text as="p" textAlign="center" textRole="compact" tone="secondary">
            Loading media processes…
          </Text>
        </Card>
      ) : runs.length === 0 ? (
        <Card paddingHorizontal={16} paddingVertical={32}>
          <Text as="p" textAlign="center" textRole="compact" tone="secondary">
            No media processes match this bounded window.
          </Text>
        </Card>
      ) : (
        <DiagnosticsSplitPane
          storageKey="diagnostics-media-process-details"
          revealKey={filters.processId}
          breakpoint="xl"
          secondaryOnMobile
          minHeight={384}
          primary={
            <ProcessList
              {...list}
              runs={runs}
              selectedId={selected?.id}
              onSelect={(processId) => onFiltersChange({ ...filters, processId })}
            />
          }
          secondary={
            selected ? (
              <ProcessDetail run={selected} onOpenChannel={onOpenChannel} />
            ) : (
              <Card backgroundColor="transparent" padding={24}>
                <Text as="p" textRole="compact" tone="secondary">
                  The selected media process is outside this page. Adjust the filters or return to a newer
                  page.
                </Text>
              </Card>
            )
          }
        />
      )}
    </Stack>
  );
};

export { PlayoutDiagnostics };
