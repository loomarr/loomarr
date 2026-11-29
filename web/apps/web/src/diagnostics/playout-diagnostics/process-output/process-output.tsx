import * as diagnosticsApi from "@loomarr/api/endpoints/diagnostics";
import { Action, Card, Icon, icons, Stack, Surface, Text, Tooltip } from "@loomarr/design-system";
import { SearchField } from "@loomarr/design-system/fields";
import { useQuery } from "@tanstack/react-query";
import { type ComponentProps, type UIEvent, useEffect, useMemo, useRef, useState } from "react";
import { ErrorState } from "@/components/loomarr/feedback/error-state";
import type { ProcessOutputProps } from "./process-output.type";
import { OutputError, readOutput, visibleOutput } from "./read-output";

const ProcessOutput = ({ run }: ProcessOutputProps) => {
  const [search, setSearch] = useState("");
  const [wrap, setWrap] = useState(true);
  const [follow, setFollow] = useState(run.status === "running");
  const [timestamps, setTimestamps] = useState(true);
  const scrollRef = useRef<HTMLPreElement>(null);
  // The output is plain text, read by hand, but keyed by its URL so the run's frames reach it.
  const query = useQuery({
    queryKey: diagnosticsApi.getGetDiagnosticProcessOutputQueryKey(run.id),
    queryFn: () => readOutput(run.id),
    retry: false,
  });
  const visible = useMemo(
    () => visibleOutput(query.data?.text ?? "", search, timestamps),
    [query.data?.text, search, timestamps],
  );
  // The rendered output is an intentional trigger: each live refresh should advance the tail.
  // biome-ignore lint/correctness/useExhaustiveDependencies: visible changes when filtered output changes
  useEffect(() => {
    if (follow && scrollRef.current) scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
  }, [follow, query.data?.text, search, timestamps]);

  const download = async () => {
    const output = query.data ?? (await readOutput(run.id));
    const url = URL.createObjectURL(new Blob([output.text], { type: "text/plain" }));
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = `loomarr-process-${run.id}.log`;
    anchor.click();
    URL.revokeObjectURL(url);
  };

  if (query.error instanceof OutputError && query.error.status === 410)
    return (
      <Card padding={16}>
        <Text as="p" textRole="compact" tone="secondary">
          Output retention expired. Run metadata remains available.
        </Text>
      </Card>
    );
  if (query.error instanceof OutputError && query.error.status === 501)
    return (
      <Card padding={16}>
        <Text as="p" textRole="compact" tone="secondary">
          Process output is unavailable in this runtime.
        </Text>
      </Card>
    );
  if (query.isError) return <ErrorState error={query.error} onRetry={() => query.refetch()} />;
  if (query.isPending)
    return (
      <Text as="p" textRole="compact" tone="secondary">
        Loading retained Process output…
      </Text>
    );

  return (
    <Stack gap="2">
      <Stack align="center" direction="row" gap="inline" wrap>
        <Surface backgroundColor="transparent" borderWidth={0} flexBasis={192} flexGrow={1} minWidth={0}>
          <SearchField
            label="Search Process output"
            labelHidden
            onChangeText={setSearch}
            placeholder="Search output"
            value={search}
          />
        </Surface>
        <Action aria-pressed={wrap} onPress={() => setWrap(!wrap)} selected={wrap} tone="secondary">
          Wrap
        </Action>
        <Tooltip content="Keep the newest output line in view">
          <Action aria-pressed={follow} onPress={() => setFollow(!follow)} selected={follow} tone="secondary">
            Follow tail
          </Action>
        </Tooltip>
        <Action
          aria-pressed={timestamps}
          onPress={() => setTimestamps(!timestamps)}
          selected={timestamps}
          tone="secondary"
        >
          Timestamps
        </Action>
        <Action icon="download" onPress={() => void download()} variant="outline">
          Download output
        </Action>
      </Stack>
      {(query.data.truncated || query.data.discarded > 0) && (
        <Stack align="center" direction="row" gap="1" render="p">
          <Icon decorative glyph={icons.alert} size="compact" tone="warning" />
          <Text as="span" textRole="hint" tone="warning">
            Output is truncated; {query.data.discarded} earlier lines were discarded.
          </Text>
        </Stack>
      )}
      <Card
        ref={scrollRef as ComponentProps<typeof Card>["ref"]}
        render="pre"
        backgroundColor="$surfaceCanvas"
        margin={0}
        maxHeight={448}
        onScroll={(event: UIEvent<HTMLElement>) => {
          const output = event.currentTarget;
          if (follow && output.scrollHeight - output.scrollTop - output.clientHeight > 24) setFollow(false);
        }}
        overflow="auto"
        padding={12}
        style={{ whiteSpace: wrap ? "pre-wrap" : "pre", overflowWrap: wrap ? "break-word" : "normal" }}
      >
        <Text as="span" textRole="mono" tone="primary">
          {visible || "No retained output matches this search."}
        </Text>
      </Card>
    </Stack>
  );
};

export { ProcessOutput };
