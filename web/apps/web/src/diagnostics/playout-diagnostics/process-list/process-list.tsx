import { Card, PressableRow, Stack, StatusDot, Text } from "@loomarr/design-system";
import type { ComponentProps } from "react";
import { useMinWidth, XL_WIDTH } from "../../diagnostics-split-pane";
import { formatTime, tone } from "../process-format";
import type { ProcessListProps } from "./process-list.type";

const ProcessList = ({ runs, selectedId, onSelect, listRef, virtualizer }: ProcessListProps) => {
  // The list is capped at 55% of the window until the split pane has room beside it.
  const wide = useMinWidth(XL_WIDTH);
  return (
    <Card
      ref={listRef as ComponentProps<typeof Card>["ref"]}
      height={Math.min(Math.max(virtualizer.getTotalSize(), 152), 640)}
      maxHeight={wide ? 640 : "55vh"}
      // A Card holds its height; the list has to give way to a short pane and scroll.
      flexShrink={1}
      overflowX="hidden"
      overflowY="auto"
    >
      <ul
        style={{
          flexShrink: 0,
          height: `${virtualizer.getTotalSize()}px`,
          position: "relative",
          width: "100%",
        }}
        aria-label="Media processes"
      >
        {virtualizer.getVirtualItems().map((virtualRow) => {
          const run = runs[virtualRow.index];
          if (!run) return null;
          return (
            <li
              key={run.id}
              data-index={virtualRow.index}
              style={{
                height: `${virtualRow.size}px`,
                left: 0,
                position: "absolute",
                top: 0,
                transform: `translateY(${virtualRow.start}px)`,
                width: "100%",
              }}
            >
              <PressableRow
                aria-pressed={selectedId === run.id}
                divided
                onPress={() => onSelect(run.id)}
                selected={selectedId === run.id}
              >
                <Stack gap="1" width="100%">
                  <Stack align="center" direction="row" gap="inline" justify="between" render="span">
                    <Text as="strong" numberOfLines={1} strong textRole="cardLabel" tone="primary">
                      {run.purpose}
                    </Text>
                    <Text as="span" textRole="hint" tone="primary">
                      <Stack align="center" direction="row" gap="1" render="span">
                        <StatusDot tone={tone(run.status)} label={run.status} />
                        {run.status}
                      </Stack>
                    </Text>
                  </Stack>
                  <Text as="span" numberOfLines={1} textAlign="left" textRole="hint" tone="secondary">
                    {run.target ?? run.id}
                  </Text>
                  <Text as="time" textAlign="left" textRole="hint" tone="secondary">
                    {formatTime(run.startedAt)}
                  </Text>
                </Stack>
              </PressableRow>
            </li>
          );
        })}
      </ul>
    </Card>
  );
};

export { ProcessList };
