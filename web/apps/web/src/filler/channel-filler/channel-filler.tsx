import * as channelsApi from "@loomarr/api/endpoints/channels";
import type { PodEntryDTO } from "@loomarr/api/models/podEntryDTO";
import { unwrap } from "@loomarr/api/unwrap";
import { pluralize } from "@loomarr/core/format";
import { Action, Card, Disclosure, Stack, Text, TextLink } from "@loomarr/design-system";
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { usePlaceLabel } from "@/components/loomarr/settings/installation-location";
import { eraOf } from "@/lib/era-dates";
import { useChannelFillerDraft } from "../use-channel-filler-draft";
import { BreakFrequencyField } from "./break-frequency-field";
import { BreakPreviewCard } from "./break-preview-card";
import type { ChannelFillerProps } from "./channel-filler.type";
import { ClipPreviewDialog } from "./clip-preview-dialog";
import { CoverageCard } from "./coverage-card";
import { DraftApplyBar } from "./draft-apply-bar";
import { BREAK_LENGTH, COMMERCIAL_SPACING, DurationChoiceField } from "./duration-choice-field";
import { FillerClipList } from "./filler-clip-list";
import { FillerCriteria } from "./filler-criteria";
import { useBreakDefaults } from "./use-break-defaults";
import { useFillerCatalog } from "./use-filler-catalog";

// ChannelFiller — the per-channel filler sandbox (§10, §12), the Filler section on the
// channel page. Three parts over one live draft: the THEME criteria (era/audience/
// categories/roles), the OVERRIDES (pin "always include" / exclude "never include"), and a
// live PREVIEW of the actual break the draft would air. Editing anything re-assembles the
// break in front of you through the SAME assembler reconcile uses — nothing saved until
// Apply, which commits the draft to policy.filler and lets reconcile take over (seamless
// for the effect; draft/apply for the authoring, the one deliberate §10 exception).
const ChannelFiller = ({ channelId, policy, from }: ChannelFillerProps) => {
  const [previewingClip, setPreviewingClip] = useState<PodEntryDTO>();
  const {
    draft,
    setDraft,
    breaksPerHour,
    setBreaksPerHour,
    breakDuration,
    setBreakDuration,
    commercialSpacing,
    setCommercialSpacing,
    preview,
    isPreviewing,
    previewError,
    isDirty,
    apply,
    isApplying,
    discard,
  } = useChannelFillerDraft(channelId, policy);

  const pinned = draft.pinned ?? [];
  const excluded = draft.excluded ?? [];

  // A small shared lookup so pinned/excluded ids can render as names, and so pin can't offer a
  // clip already excluded (and vice-versa).
  //
  // ⚠ It asks for exactly THESE ids (§10 V51d), not the catalog. Reading the catalog and mapping
  // it client-side worked only while the listing was unbounded; against a 100-row page it would
  // resolve whichever pins happened to land on page one and render the rest as bare hashes.
  const { resolve, isLoading: resolving } = useFillerCatalog([...pinned, ...excluded]);

  const defaults = useBreakDefaults();

  // Coverage for the channel's SAVED selection (V29b). A filler-less install answers 501;
  // retrying that three times is noise for a diagnostic disclosure that simply renders nothing.
  const coverageQuery = channelsApi.useChannelFillerCoverage(channelId, {
    query: { retry: false },
  });
  const coverage = unwrap(coverageQuery.data);
  const poolPlaceLabel = usePlaceLabel(coverage?.geography.place);

  return (
    <Stack gap="section">
      <div>
        {/* Reached from a Filler Overview coverage card, this page is a detour out of the Filler
            area; the header's back arrow goes to the channel list, so the detour gets its own way
            home (#1817, decided on #1908). The Settings index's "← Manage" link is the pattern. */}
        {from === "filler" ? (
          <Stack align="start" marginBottom={12}>
            <Action accessibilityRole="link" icon="goBack" render={<Link to="/filler" />} variant="ghost">
              Filler overview
            </Action>
          </Stack>
        ) : null}
        <Text as="h2" textRole="headline" strong>
          Filler
        </Text>
        <Text as="p" textRole="compact" tone="secondary">
          This channel picks its commercials and clips automatically. Only change these settings if it needs
          something different.
        </Text>
      </div>

      <CoverageCard
        coverage={coverage}
        placeLabel={poolPlaceLabel}
        isLoading={coverageQuery.isLoading}
        hasError={Boolean(coverageQuery.error)}
      />

      <Card gap={20} padding={20} render="section">
        <div>
          <Text as="h3" textRole="heading">
            Choose what fits
          </Text>
          <Text as="p" textRole="compact" tone="secondary">
            Start broad. Add only the filters this channel really needs. Clips come from your{" "}
            <TextLink render={<Link to="/filler/library" />} tone="primary" underline="hover">
              filler library
            </TextLink>
            .
          </Text>
        </div>

        <BreakFrequencyField
          value={breaksPerHour}
          defaultValue={defaults.breaksPerHour}
          disabled={isApplying}
          onChange={setBreaksPerHour}
        />

        <DurationChoiceField
          choice={BREAK_LENGTH}
          value={breakDuration}
          defaultValue={defaults.breakDuration}
          disabled={isApplying}
          onChange={setBreakDuration}
        />

        <DurationChoiceField
          choice={COMMERCIAL_SPACING}
          value={commercialSpacing}
          defaultValue={defaults.commercialSpacing}
          disabled={isApplying}
          onChange={setCommercialSpacing}
        />

        {/* scopeEra so the criteria panel can SHOW that a blank era follows the channel's own
            (§10 V51f) — the server has always applied it, and nothing said so. */}
        <FillerCriteria
          selection={draft}
          onChange={setDraft}
          disabled={isApplying}
          scopeEra={eraOf(policy?.scope?.dates)}
          programmingDates={policy?.scope?.dates}
          installationGeography={{ country: defaults.homeCountry, place: defaults.homePlace }}
          defaultRoles={coverage?.defaultRoles}
        />
      </Card>

      <Disclosure
        label="Specific clips (advanced)"
        description={`${
          pinned.length + excluded.length === 0
            ? "None set."
            : `${pluralize(pinned.length + excluded.length, "saved override")}.`
        } Always include, or never include, particular clips.`}
      >
        <Stack gap="4">
          <FillerClipList
            label="Prefer on this channel"
            hint="Play these clips ahead of automatic rotation, even when year, audience, or topics differ. Location, type, and length restrictions still apply. Preferred clips may repeat."
            ids={pinned}
            onChange={(next) => setDraft({ ...draft, pinned: next })}
            resolve={resolve}
            resolving={resolving}
            disabled={isApplying}
            excludeIds={excluded}
          />
          <FillerClipList
            label="Exclude from this channel"
            hint="Never play these clips on this channel. Exclusion wins over a preference."
            ids={excluded}
            onChange={(next) => setDraft({ ...draft, excluded: next })}
            resolve={resolve}
            resolving={resolving}
            disabled={isApplying}
            excludeIds={pinned}
          />
        </Stack>
      </Disclosure>

      <BreakPreviewCard
        preview={preview}
        isPreviewing={isPreviewing}
        hasError={Boolean(previewError)}
        onPreviewClip={setPreviewingClip}
      />

      {isDirty && <DraftApplyBar isApplying={isApplying} onApply={apply} onDiscard={discard} />}

      <ClipPreviewDialog clip={previewingClip} onClose={() => setPreviewingClip(undefined)} />
    </Stack>
  );
};

export { ChannelFiller };
