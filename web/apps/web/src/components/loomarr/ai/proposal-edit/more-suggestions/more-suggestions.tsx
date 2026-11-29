import { Action, Card, Details, Stack, Text } from "@loomarr/design-system";
import { PickRow } from "../pick-row";
import type { MoreSuggestionsProps } from "./more-suggestions.type";

const MoreSuggestions = ({
  suggestions,
  editable,
  disabled,
  findingMore,
  episodeSelectionPreview,
  renderFeedback,
  onAdd,
  onFindMore,
}: MoreSuggestionsProps) => (
  <Card>
    <Stack paddingHorizontal={12} paddingVertical={10}>
      <Details
        summary={
          <>
            <Text as="span" textRole="cardLabel">
              More suggestions
            </Text>
            <Text as="span" style={{ marginInlineStart: 8 }} textRole="compact" tone="secondary">
              {suggestions.length} {suggestions.length === 1 ? "option" : "options"}
            </Text>
          </>
        }
        textRole="cardLabel"
      >
        <Stack marginTop={8}>
          <Text as="p" textRole="compact" tone="secondary">
            Add any that belong on your channel.
          </Text>
        </Stack>
        <Stack borderColor="$borderDecorative" borderTopWidth={1} marginTop={8} render="ul">
          {suggestions.map((pick, index) => (
            <PickRow
              key={pick.key || `unkeyed-${pick.item.name}`}
              last={index === suggestions.length - 1}
              pick={pick}
              included
              editable={editable}
              disabled={disabled}
              episodeSelectionPreview={episodeSelectionPreview}
              feedback={renderFeedback?.(pick.item)}
              onAdd={() => onAdd(pick)}
            />
          ))}
        </Stack>
        {onFindMore && (
          <Stack direction="row" marginTop={8}>
            <Action
              disabled={disabled || findingMore}
              icon={findingMore ? "loading" : undefined}
              onPress={onFindMore}
              variant="ghost"
            >
              {findingMore ? "Finding more suggestions…" : "Find more suggestions"}
            </Action>
          </Stack>
        )}
      </Details>
    </Stack>
  </Card>
);

export { MoreSuggestions };
