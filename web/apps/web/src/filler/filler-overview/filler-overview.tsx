import * as fillerApi from "@loomarr/api/endpoints/filler";
import type { FillerReadinessDTO } from "@loomarr/api/models/fillerReadinessDTO";
import type { PoolChannelDTO } from "@loomarr/api/models/poolChannelDTO";
import type { PoolChannelDTOLevel } from "@loomarr/api/models/poolChannelDTOLevel";
import type { UnusedClipsDTO } from "@loomarr/api/models/unusedClipsDTO";
import type { UnusedClipsDTOReason } from "@loomarr/api/models/unusedClipsDTOReason";
import { unwrap } from "@loomarr/api/unwrap";
import { formatDuration, pluralize } from "@loomarr/core/format";
import {
  Action,
  Card,
  Grid,
  Stack,
  StatusLabel,
  type StatusTone,
  Text,
  TextLink,
} from "@loomarr/design-system";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useAuth } from "@/auth/use-auth";
import { ErrorState } from "@/components/loomarr/feedback/error-state";
import type { FillerSettingsSection } from "../filler-settings-section";

type ActionBase = {
  title: string;
  description: string;
  label: string;
};

type ReadinessAction = ActionBase &
  (
    | {
        to: "/filler/settings/$section";
        section: FillerSettingsSection;
      }
    | {
        to: "/filler/incoming" | "/filler/library" | "/filler/sources";
        section?: never;
      }
  );

// This maps the readiness projection's server-owned action enum to presentation only. Priority
// and whole-workspace health are never reconstructed from subsystem counts in the browser (§10).
const readinessAction = (readiness: FillerReadinessDTO): ReadinessAction | undefined => {
  switch (readiness.nextAction) {
    case "none":
      return undefined;
    case "enable_fetch":
      return {
        title: "Turn on automatic sourcing",
        description: "Automatic source checks are off, so Loomarr cannot keep the filler catalog supplied.",
        label: "Review automation",
        to: "/filler/settings/$section",
        section: "downloads",
      };
    case "free_catalog_capacity":
      return {
        title: "The clip limit is holding back downloads",
        description: `Your channels need more than the ${pluralize(readiness.actionCount ?? 0, "clip")} you have, and too few have made way. Raise the limit, or remove clips you don't want.`,
        label: "Review limits",
        to: "/filler/settings/$section",
        section: "storage",
      };
    case "free_disposable_space":
      return {
        title: "This drive needs room",
        description:
          "Loomarr paused new filler before it used space kept for this device. Check for old temporary downloads or choose what to do next.",
        label: "Review storage",
        to: "/filler/sources",
      };
    case "choose_another_folder":
      return {
        title: "Loomarr cannot check this drive",
        description: "Choose a filler folder on a drive whose free space Loomarr can measure safely.",
        label: "Choose folder",
        to: "/filler/settings/$section",
        section: "folders",
      };
    case "change_storage_limit":
      return {
        title: "Filler reached its allowance",
        description: "Remove clips or give the filler library more room to resume automatic sourcing.",
        label: "Review storage",
        to: "/filler/settings/$section",
        section: "storage",
      };
    case "retry_acquisition":
      return {
        title: "A download needs another try",
        description: `${pluralize(readiness.actionCount ?? 0, "item")} could not finish downloading.`,
        label: "Open Incoming",
        to: "/filler/incoming",
      };
    case "retry_failed_work":
      return {
        title: "Some filler can be retried",
        description: `${pluralize(readiness.actionCount ?? 0, "item")} hit a recoverable processing problem.`,
        label: "Open Incoming",
        to: "/filler/incoming",
      };
    case "review_incoming":
      return {
        title: "A few clips need your help",
        description: `${pluralize(readiness.actionCount ?? 0, "clip")} ${readiness.actionCount === 1 ? "needs" : "need"} a choice before preparation can continue.`,
        label: "Review clips",
        to: "/filler/incoming",
      };
    case "add_filler":
      return {
        title: "Add filler to get started",
        description: "No playable filler is available yet. Add a source or drop in your own clips.",
        label: "Open sources",
        to: "/filler/sources",
      };
    case "improve_channel_coverage": {
      const channel = readiness.pool.channels.find(
        (candidate) => candidate.channelId === readiness.channelId,
      );
      return {
        title: "A channel needs better filler coverage",
        description: channel
          ? `${channel.number} · ${channel.name} has a playable pool, but its coverage is still thin.`
          : "At least one channel has a playable pool, but its coverage is still thin.",
        label: "Browse library",
        to: "/filler/library",
      };
    }
    default: {
      const unhandled: never = readiness.nextAction;
      return unhandled;
    }
  }
};

// A coverage card's level badge. The words are the web mock's ("Good match", "Years loosened",
// "Bumpers only"; it draws no audience-only card, so that one borrows the coverage meter's
// label). The tones are NOT the mock's: it painted the worst rung green and the best amber, and
// the redesign map (#1659) corrects that so green means good and red means nothing to play.
// Keyed by the generated union, so a new rung is a compile error here.
const COVERAGE_BADGE: Record<PoolChannelDTOLevel, { label: string; tone: StatusTone }> = {
  exact: { label: "Good match", tone: "ok" },
  widened: { label: "Years loosened", tone: "warn" },
  bumper_card: { label: "Bumpers only", tone: "error" },
};

// The numbers a coverage card shows. Channels whose numbers all match share one pool.
const coverageKey = (channel: PoolChannelDTO) =>
  [channel.level, channel.durationMs, channel.total, channel.categories, channel.brands].join("|");

const sharedPool = (channels: PoolChannelDTO[]): PoolChannelDTO | undefined => {
  const [first] = channels;
  return first &&
    channels.length > 1 &&
    channels.every((channel) => coverageKey(channel) === coverageKey(first))
    ? first
    : undefined;
};

const CoverageCard = ({ coverage, title }: { coverage: PoolChannelDTO; title: ReactNode }) => {
  const badge = COVERAGE_BADGE[coverage.level];
  return (
    <Card padding={16}>
      <Stack align="start" direction="row" gap="control" justify="between">
        <Stack align="start" minWidth={0}>
          {title}
          <Stack marginTop={4}>
            <Text as="p" textRole="compact" tone="secondary">
              {coverage.level === "bumper_card"
                ? "Only a bumper card"
                : `${formatDuration(coverage.durationMs)} playable · ${pluralize(coverage.total, "clip")}`}
            </Text>
          </Stack>
        </Stack>
        <StatusLabel tone={badge.tone}>{badge.label}</StatusLabel>
      </Stack>
      <Stack marginTop={12}>
        <Text as="p" textRole="hint" tone="secondary">
          {coverage.categories} {coverage.categories === 1 ? "category" : "categories"} ·{" "}
          {pluralize(coverage.brands, "brand")}
        </Text>
      </Stack>
    </Card>
  );
};

// Why clips fit no channel, worded to follow a count: "3 from the wrong years". Keyed by the
// generated union, so a new reason is a compile error here.
const UNUSED_REASON: Record<Exclude<UnusedClipsDTOReason, "holiday">, string> = {
  facts: "with missing details",
  era: "from the wrong years",
  role: "of the wrong kind",
  duration: "of the wrong length",
  quality: "of too low quality",
  category: "in categories left out",
  audience: "for the wrong audience",
  geography: "from the wrong area",
  network: "for another network",
  excluded: "excluded by hand",
  season: "for a holiday your country doesn’t keep",
  language: "in the wrong language",
};

// How many clips are due to be deleted because no channel can play them, and why (#5135), and how many
// because their holiday has enough others (#5154). The week each one gets is the server's; this says
// only that it has one.
const UnusedClips = ({ unused }: { unused: UnusedClipsDTO[] }) => {
  let unfit = 0;
  let spare = 0;
  const reasons: string[] = [];
  for (const { reason, clips } of unused) {
    if (reason === "holiday") {
      spare += clips;
      continue;
    }
    unfit += clips;
    reasons.push(`${clips} ${UNUSED_REASON[reason]}`);
  }
  return (
    <>
      {unfit > 0 && (
        <Text as="p" textRole="compact" tone="secondary">
          {unfit === 1 ? "1 downloaded clip doesn’t" : `${unfit} downloaded clips don’t`} fit any channel:{" "}
          {reasons.join(", ")}. Loomarr deletes a downloaded clip after a week without a channel that can play
          it.
        </Text>
      )}
      {spare > 0 && (
        <Text as="p" textRole="compact" tone="secondary">
          {spare === 1 ? "1 holiday commercial is" : `${spare} holiday commercials are`} more than your
          channels need for the season. Loomarr keeps the ones you’ve seen least and deletes the rest after a
          week.
        </Text>
      )}
    </>
  );
};

const FillerOverview = () => {
  const { isAdmin } = useAuth();
  const readinessQuery = fillerApi.useFillerReadiness();
  const readiness = unwrap(readinessQuery.data, (body) => body);

  if (readinessQuery.error) {
    return <ErrorState error={readinessQuery.error} onRetry={() => readinessQuery.refetch()} />;
  }
  // The route's loader ensured the readiness, and its error view takes a first read that fails, so
  // the Overview always opens on it. A failed refresh after that is the branch above.
  if (!readiness) return null;

  const action = readinessAction(readiness);
  const shared = sharedPool(readiness.pool.channels);

  return (
    <Stack gap="section">
      {/* Normal is quiet and the exception is loud (#1817, decided on #1908). Amber is the brand's
          action colour, so a state where nothing needs doing doesn't wear it: the ready card is
          plain, with the same green dot as the healthy watch line above it. */}
      {action ? (
        <Card padding={20} tone="caution">
          <Stack align="start" direction={{ base: "column", sm: "row" }} gap="4">
            <Stack flexBasis="0%" flexGrow={1} flexShrink={1} minWidth={0}>
              <StatusLabel tone="warn">Action recommended</StatusLabel>
              <Stack marginTop={12}>
                <Text as="h2" textRole="title">
                  {action.title}
                </Text>
              </Stack>
              <Stack marginTop={4} maxWidth={768}>
                <Text as="p" textRole="compact" tone="secondary">
                  {action.description}
                </Text>
              </Stack>
              {/* Every destination behind the button is admin-only, so a member got a button
                  that bounced. They get the state and who can act on it instead. */}
              {isAdmin ? null : (
                <Stack marginTop={8}>
                  <Text as="p" textRole="compact" tone="secondary">
                    An admin can sort this out from Filler › Manage.
                  </Text>
                </Stack>
              )}
            </Stack>
            {isAdmin ? (
              <Action
                accessibilityRole="link"
                render={
                  action.section ? (
                    <Link to="/filler/settings/$section" params={{ section: action.section }} />
                  ) : (
                    <Link to={action.to} />
                  )
                }
              >
                {action.label}
              </Action>
            ) : null}
          </Stack>
        </Card>
      ) : (
        <Card alignItems="center" flexDirection="row" gap={10} padding={16}>
          <Stack
            aria-hidden
            backgroundColor="$stateSuccess"
            borderRadius={999}
            flexShrink={0}
            height={8}
            render="span"
            width={8}
          />
          <Stack minWidth={0}>
            <Text as="h2" textRole="heading">
              Filler is working on its own
            </Text>
            <Text as="p" textRole="compact" tone="secondary">
              Loomarr is preparing clips automatically. Nothing needs your attention.
            </Text>
          </Stack>
        </Card>
      )}

      <UnusedClips unused={readiness.unused} />

      <section aria-labelledby="coverage-heading">
        <Stack align="end" direction="row" gap="control" justify="between" marginBottom={12} wrap>
          <div>
            <Text as="h2" id="coverage-heading" textRole="headline" strong>
              Channel coverage
            </Text>
            <Text as="p" textRole="compact" tone="secondary">
              See how much filler each channel has ready to play.
            </Text>
          </div>
          <Action accessibilityRole="link" render={<Link to="/filler/library" />} variant="outline">
            Browse library
          </Action>
        </Stack>
        {readiness?.pool.channels.length ? (
          <Grid columnGap="3" columns={{ base: 1, md: 2, lg: 3 }} rowGap="3">
            {shared ? (
              // Every channel draws the same pool, so one card says it once instead of repeating
              // identical numbers per channel (#2733).
              <CoverageCard
                coverage={shared}
                title={
                  <Text as="p" textRole="label">
                    All {readiness.pool.channels.length} channels
                  </Text>
                }
              />
            ) : (
              readiness.pool.channels.map((channel) => (
                <CoverageCard
                  key={channel.channelId}
                  coverage={channel}
                  title={
                    <TextLink
                      render={
                        <Link
                          to="/channels/$id/filler"
                          params={{ id: channel.channelId }}
                          search={{ from: "filler" }}
                        />
                      }
                      tone="inherit"
                      underline="hover"
                    >
                      <Text as="span" textRole="cardLabel" tone="primary">
                        {channel.number} · {channel.name}
                      </Text>
                    </TextLink>
                  }
                />
              ))
            )}
          </Grid>
        ) : (
          <Card padding={16}>
            <Text as="p" textRole="compact" tone="secondary">
              {readinessQuery.error
                ? "Channel coverage is temporarily unavailable."
                : "No live channels need filler coverage yet."}
            </Text>
          </Card>
        )}
      </section>
    </Stack>
  );
};

export { FillerOverview, readinessAction };
