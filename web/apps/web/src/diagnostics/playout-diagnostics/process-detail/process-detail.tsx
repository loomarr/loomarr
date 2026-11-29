import * as diagnosticsApi from "@loomarr/api/endpoints/diagnostics";
import { Action, Card, Grid, Stack, StatusDot, Text } from "@loomarr/design-system";
import { ErrorState } from "@/components/loomarr/feedback/error-state";
import { CopyValue } from "../../copy-value";
import { formatTime, tone } from "../process-format";
import { ProcessOutput } from "../process-output";
import type { ProcessDetailProps } from "./process-detail.type";

const ProcessDetail = ({ run, onOpenChannel }: ProcessDetailProps) => {
  const query = diagnosticsApi.useGetDiagnosticProcess(run.id, { query: { retry: false } });
  const detail = query.data?.status === 200 ? query.data.data : undefined;
  const latest = detail?.progress.at(-1);
  return (
    <Card aria-label="Selected media process" gap={16} padding={16} render="section">
      <Stack align="start" direction="row" gap="inline" justify="between" wrap>
        <div>
          <Text as="h3" textRole="heading">
            {run.purpose}
          </Text>
          <Text as="p" textRole="hint" tone="secondary">
            Started {formatTime(run.startedAt)}
          </Text>
        </div>
        <Text as="span" textRole="compact">
          <Stack align="center" direction="row" gap="2" render="span">
            <StatusDot tone={tone(run.status)} label={run.status} />
            {run.status}
          </Stack>
        </Text>
      </Stack>
      <Grid columns={{ base: 1, sm: 2, lg: 3 }} gap="2">
        <div>
          <Text as="span" textRole="hint" tone="secondary">
            Run ID
          </Text>
          <CopyValue label="Run ID" value={run.id} />
        </div>
        {run.channelId && (
          <div>
            <Text as="span" textRole="hint" tone="secondary">
              Channel
            </Text>
            <Stack direction="row">
              <CopyValue label="Channel" value={run.channelId} />
              {onOpenChannel && (
                <Action
                  icon="external"
                  layout="icon"
                  onPress={() => onOpenChannel(run.channelId ?? "")}
                  variant="ghost"
                >
                  Open Channel
                </Action>
              )}
            </Stack>
          </div>
        )}
        {run.jobId && (
          <div>
            <Text as="span" textRole="hint" tone="secondary">
              Job
            </Text>
            <CopyValue label="Job" value={run.jobId} />
          </div>
        )}
        <Stack>
          <Text as="span" textRole="hint" tone="secondary">
            Executable
          </Text>
          <Text as="p" textRole="compact">
            {run.executable ?? "Unavailable"}
            {run.executableVersion ? ` · ${run.executableVersion}` : ""}
          </Text>
        </Stack>
        <Stack>
          <Text as="span" textRole="hint" tone="secondary">
            Target
          </Text>
          <Text as="p" textRole="compact" wordBreak="break-all">
            {run.target ?? "Unavailable"}
          </Text>
        </Stack>
        <Stack>
          <Text as="span" textRole="hint" tone="secondary">
            Ended
          </Text>
          <Text as="p" textRole="compact">
            {formatTime(run.endedAt)}
          </Text>
        </Stack>
      </Grid>
      {query.isError ? (
        <ErrorState error={query.error} onRetry={() => query.refetch()} />
      ) : latest ? (
        <Card
          aria-label="Latest Process progress"
          flexDirection="row"
          flexWrap="wrap"
          gap="5"
          padding={12}
          role="status"
        >
          <Text as="span" textRole="compact">
            Frame <strong>{latest.frame}</strong>
          </Text>
          <Text as="span" textRole="compact">
            Speed <strong>{latest.speed.toFixed(2)}×</strong>
          </Text>
          <Text as="span" textRole="compact">
            Output time <strong>{(latest.outTimeMs / 1000).toFixed(1)}s</strong>
          </Text>
          {detail?.progressTruncated && (
            <Text as="span" textRole="compact" tone="warning">
              Earlier progress samples omitted
            </Text>
          )}
        </Card>
      ) : (
        <Text as="p" textRole="compact" tone="secondary">
          No progress samples retained for this run.
        </Text>
      )}
      <ProcessOutput key={run.id} run={run} />
    </Card>
  );
};

export { ProcessDetail };
