import { Icon, icons, Stack, Text } from "@loomarr/design-system";
import type { ActiveRuleBarProps } from "./active-rule-bar.type";

// humanWindow — windowMs (0 = whole run) as a short horizon phrase.
const humanWindow = (windowMs: number): string => {
  if (!windowMs || windowMs <= 0) return "Whole run, no rolling window";
  const hours = Math.round(windowMs / (60 * 60 * 1000));
  if (hours < 24) return `Showing ~${hours}h`;
  const days = Math.round(hours / 24);
  return days === 1 ? "Showing ~24h" : `Showing ~${days} days`;
};

// Which rule wins at the previewed moment, and how far ahead the slots reach.
const ActiveRuleBar = ({ activeRule, windowMs }: ActiveRuleBarProps) => (
  <Stack
    align="center"
    backgroundColor="$surfaceRaised"
    borderColor="borderDecorative"
    borderRadius={6}
    borderWidth={1}
    direction="row"
    gap="inline"
    paddingHorizontal={12}
    paddingVertical={10}
    wrap
  >
    <Icon decorative glyph={icons.filler} size="compact" tone="muted" />
    {activeRule.matched ? (
      <Text as="p" textRole="compact" tone="primary">
        Active rule:{" "}
        <Text as="span" textRole="cardLabel" tone="primary">
          {activeRule.label}
        </Text>{" "}
        <Text as="span" textRole="compact" tone="secondary">
          (priority {activeRule.priority})
        </Text>
      </Text>
    ) : (
      <Text as="p" textRole="compact" tone="secondary">
        No rule active: base policy
      </Text>
    )}
    <Stack marginLeft="auto" render="span">
      <Text as="span" textRole="mono">
        {humanWindow(windowMs)}
      </Text>
    </Stack>
  </Stack>
);

export { ActiveRuleBar };
