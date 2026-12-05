import { Action, Badge, Details, Stack, Text, Toggle } from "@loomarr/design-system";
import { friendlyTitleRationale } from "@/components/loomarr/ai/suggestion-language";
import { episodeSelectionLabel } from "../../episode-selection-label";
import { itemDetails, seasonLabel, stateLabel } from "../pick-model";
import type { PickRowProps } from "./pick-row.type";

const PickRow = ({
  pick,
  included,
  editable,
  disabled,
  episodeSelectionPreview,
  feedback,
  last,
  onToggle,
  onAdd,
}: PickRowProps) => {
  const state = stateLabel(pick.kind, onAdd === undefined);
  const selection = episodeSelectionLabel(pick.item, episodeSelectionPreview);
  const season = seasonLabel(pick.item);

  return (
    <Stack
      align="start"
      borderBottomWidth={last ? 0 : 1}
      borderColor="$borderDecorative"
      direction="row"
      gap="control"
      opacity={included ? 1 : 0.55}
      paddingHorizontal={4}
      paddingVertical={12}
      render="li"
    >
      {editable && onToggle && pick.key !== "" && (
        <Toggle
          label={`Include ${pick.item.name}`}
          labelHidden
          checked={included}
          disabled={disabled}
          onCheckedChange={onToggle}
        />
      )}
      <Stack flexBasis="0%" flexGrow={1} flexShrink={1} minWidth={0}>
        <Stack align="center" columnGap="2" direction="row" rowGap="1" wrap>
          <Text as="span" textDecorationLine={included ? undefined : "line-through"} textRole="cardLabel">
            {pick.item.name}
          </Text>
          {pick.item.year ? (
            <Text as="span" textRole="hint" tone="secondary">
              {pick.item.year}
            </Text>
          ) : null}
          {included ? (
            <Badge shape="square" tone={state.tone}>
              {state.text}
            </Badge>
          ) : (
            <Badge shape="square" tone="neutral">
              Not included
            </Badge>
          )}
          {season && (
            <Badge shape="square" tone="tune">
              {season}
            </Badge>
          )}
          {selection && (
            <Badge shape="square" tone="suggest">
              {selection}
            </Badge>
          )}
        </Stack>
        <Stack marginTop={4}>
          <Text as="p" textRole="hint" tone="secondary">
            {itemDetails(pick.item)}
          </Text>
        </Stack>
        {included && pick.item.rationale && (
          <Stack marginTop={6}>
            <Details fitSummary summary="Why this title?" textRole="hint" tone="secondary">
              <Stack marginTop={4} maxWidth="65ch">
                <Text as="p" textRole="compact" tone="secondary">
                  {friendlyTitleRationale(pick.item.rationale)}
                </Text>
              </Stack>
            </Details>
          </Stack>
        )}
        {included && feedback && <Stack marginTop={8}>{feedback}</Stack>}
      </Stack>
      {editable && onAdd && (
        <Action
          accessibilityLabel={`Add ${pick.item.name}`}
          disabled={disabled}
          icon="plus"
          onPress={onAdd}
          variant="outline"
        >
          Add
        </Action>
      )}
    </Stack>
  );
};

export { PickRow };
