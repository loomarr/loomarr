import { SettingEntryProvenance } from "@loomarr/api/models/settingEntryProvenance";
import { SettingKind } from "@loomarr/api/models/settingKind";
import { SettingPresentation } from "@loomarr/api/models/settingPresentation";
import { SettingResultStatus } from "@loomarr/api/models/settingResultStatus";
import { humanizeSettingKey } from "@loomarr/core/format";
import { FieldHint, Grid, GridItem, Stack, Text, useRevealOnHover } from "@loomarr/design-system";
import { useState } from "react";
import { FieldHelp } from "../../feedback";
import { AuditLine } from "./audit-line";
import { FieldNotes } from "./field-notes";
import { ProvenanceChips } from "./provenance-chips";
import { SettingControl } from "./setting-control";
import type { SettingFieldProps } from "./setting-field.type";
import { StoredSecret } from "./stored-secret";

// SettingField — one registry key as a form control (config-design §2, §3, §6). The
// same field powers the wizard and Settings; there is no parallel wizard form system.
// Everything it renders is contract data: `kind` picks the control, `enum` fills the
// options, `doc` is the help text, `provenance: env` LOCKS the field with a "set via
// environment" chip (env > database > default, visible provenance), and a secret shows
// its masked tail with replace-only editing (§4 — a stored secret is never echoed).
const SettingField = ({
  entry,
  value,
  onChange,
  result,
  compact,
  labelledBy,
  onEnvOverride,
  disabledReason,
  descriptionId,
}: SettingFieldProps) => {
  const reveal = useRevealOnHover();
  const [replacing, setReplacing] = useState(false);
  const id = `setting-${entry.key}`;
  const label = entry.label || humanizeSettingKey(entry.key);
  // `pinned` is the LOCK STATE, which is not the same question as "is this env's key".
  // An unlocked key (§3.1) resolves as `db` while its variable is still set, so it is
  // editable — but still overriding, which the badge has to say.
  // ⚠ A pinned VALUE is real, so it is shown read-only at full strength, never in the dimmed
  // disabled look that reads as an empty placeholder (#2759): every control takes `readOnly`.
  const pinned = entry.provenance === SettingEntryProvenance.env;
  const invalid = result?.status === SettingResultStatus.invalid;
  const inlineSwitch = entry.kind === SettingKind.bool && entry.presentation === SettingPresentation.switch;
  const problem = invalid ? result?.problem : undefined;
  // Compact mode renders none of the explanatory elements, so pointing at one would be a dangling
  // reference. Full fields associate the ordinary help, any unavailable reason, and the server's
  // validation problem: `role="alert"` announces that once as it appears, and the description is
  // what a screen reader repeats when the operator comes back to the field to fix it.
  const describedBy = compact
    ? undefined
    : [
        entry.doc ? `${id}-doc` : undefined,
        disabledReason ? `${id}-unavailable` : undefined,
        problem ? `${id}-problem` : undefined,
        descriptionId,
      ]
        .filter(Boolean)
        .join(" ") || undefined;

  // A stored secret renders as its masked tail until the operator opts into replacing it.
  const secretLocked = entry.secret && entry.set && !replacing;

  const control = (
    <SettingControl
      describedBy={describedBy}
      disabledReason={disabledReason}
      entry={entry}
      id={id}
      invalid={invalid}
      label={label}
      labelledBy={labelledBy}
      onChange={onChange}
      pinned={pinned}
      value={value}
    />
  );

  // Compact: the control alone. The secret replace-flow is kept — a stored secret must never
  // render its value, in a table cell least of all.
  if (compact) {
    return (
      <Stack minWidth={0}>
        {secretLocked ? (
          <Text as="span" textRole="mono">
            {entry.preview ?? "stored"}
          </Text>
        ) : (
          control
        )}
      </Stack>
    );
  }

  return (
    // The audit line reveals on hover/focus of the whole field. The handlers are
    // decorative: the controls inside are what take focus.
    <Grid
      {...reveal.rowProps}
      align={inlineSwitch ? "center" : "stretch"}
      // Rows stay packed at the top: a field beside a taller one is stretched to its height.
      alignContent="flex-start"
      columnGap="4"
      columns={inlineSwitch ? ["minmax(0,1fr)", "auto"] : 1}
      data-setting-field=""
      // Anchors the absolutely positioned hidden help copy to this field.
      position="relative"
      rowGap="1.5"
    >
      <Stack align="center" direction="row" gap="inline">
        <Text as="label" htmlFor={id} textRole="label">
          {label}
        </Text>
        {/* The registry's one plain sentence sits under the field; the rest of the help (trade-offs,
            units, edge cases) waits behind this (i), so the form reads at a glance (#2741). */}
        {entry.detail && <FieldHelp label={label}>{entry.detail}</FieldHelp>}
        <ProvenanceChips
          entry={entry}
          label={label}
          onEnvOverride={onEnvOverride}
          pinned={pinned}
          result={result}
        />
      </Stack>

      {secretLocked ? (
        <StoredSecret
          preview={entry.preview}
          onReplace={() => {
            setReplacing(true);
            onChange("");
          }}
        />
      ) : (
        control
      )}

      <FieldNotes caution={entry.caution} disabledReason={disabledReason} doc={entry.doc} id={id} />

      {entry.updatedAt && (
        <AuditLine
          shown={reveal.shown}
          spansRow={inlineSwitch}
          updatedAt={entry.updatedAt}
          updatedBy={entry.updatedBy}
          updatedByYou={entry.updatedByYou}
        />
      )}

      {problem && (
        <GridItem span="full">
          <FieldHint id={`${id}-problem`} role="alert" tone="error">
            {problem}
          </FieldHint>
        </GridItem>
      )}
    </Grid>
  );
};

export { SettingField };
