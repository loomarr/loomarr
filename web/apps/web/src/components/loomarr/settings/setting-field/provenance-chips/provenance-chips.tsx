import { SettingResultStatus } from "@loomarr/api/models/settingResultStatus";
import { Action, Stack, StatusLabel } from "@loomarr/design-system";
import type { ProvenanceChipsProps } from "./provenance-chips.type";

// Where a setting's value comes from, beside its label: the environment lock, an override of it,
// and a save the environment refused.
const ProvenanceChips = ({ entry, label, pinned, result, onEnvOverride }: ProvenanceChipsProps) => {
  const overriding = entry.envOverride === true;
  // Offer the affordance only where it can actually do something: the environment must set
  // the key, and the surface must have supplied a handler.
  const canUnlock = onEnvOverride !== undefined && entry.envPinnable === true;
  return (
    <>
      {/* THE LOCK IS THE CONTROL (config-design §3.1). The chip already says why the field
          is read-only, so hanging a separate "unlock" button beside it would put the
          explanation and the way out in two places — the operator reads "set via
          environment", and the thing to click is somewhere else. Clicking the lock opens
          it; clicking the open lock hands the key back.

          Still a plain label when no handler is supplied: a read-only surface keeps the
          pre-3.1 state exactly, rather than rendering a button that does nothing. */}
      {pinned &&
        (canUnlock ? (
          // The padlock is the DS's compact ghost icon action; the state beside it is the quiet
          // dot and word (#2784). The padlock's name carries the action, or a screen-reader user
          // hears "set via environment" and has to guess. The hover tell (the label warming to
          // `signal`, the padlock springing open) is not carried: the DS draws a pressed icon
          // action with its one focus outline and no colour swap.
          <Stack align="center" direction="row" gap="1.5">
            <Action compact icon="locked" layout="icon" onPress={() => onEnvOverride(true)} variant="ghost">
              {`Unlock ${label} to edit it here, currently set by ${entry.envVar ?? "the environment"}`}
            </Action>
            <StatusLabel tone="off">Set via environment</StatusLabel>
          </Stack>
        ) : (
          <StatusLabel tone="off">Set via environment</StatusLabel>
        ))}
      {/* Overriding is a DIFFERENT state from both locked and ordinary-db, and it names the
          variable: "set via environment" on an editable field would contradict itself, and a
          bare `db` chip would imply the environment never mentioned this key. */}
      {overriding &&
        (canUnlock ? (
          // The name starts with the visible word (WCAG 2.5.3), then says what the press does.
          <StatusLabel
            aria-label={`Overriding ${entry.envVar ?? "the environment"}: hand ${label} back, your saved value is kept`}
            onPress={() => onEnvOverride(false)}
            tone="warn"
          >
            Overriding {entry.envVar ?? "the environment"}
          </StatusLabel>
        ) : (
          <StatusLabel tone="warn">Overriding {entry.envVar ?? "the environment"}</StatusLabel>
        ))}
      {result?.status === SettingResultStatus.pinned && !pinned && (
        <StatusLabel tone="warn">Not saved: pinned</StatusLabel>
      )}
    </>
  );
};

export { ProvenanceChips };
