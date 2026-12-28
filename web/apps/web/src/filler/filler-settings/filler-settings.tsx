import * as fillerApi from "@loomarr/api/endpoints/filler";
import { SettingKey } from "@loomarr/api/models/settingKey";
import type { SettingPreset } from "@loomarr/api/models/settingPreset";
import { unwrap } from "@loomarr/api/unwrap";
import { goDurationMinutes } from "@loomarr/core/format";
import { Action, Card, Grid, Icon, icons, PressableRow, Stack, Text, TextLink } from "@loomarr/design-system";
import { Link, useNavigate } from "@tanstack/react-router";
import { BrowserSelectControl } from "@/client-adapters";
import { type SettingsBlock, SettingsPage } from "@/settings/settings-page";
import { useSettingsEntries } from "@/settings/use-settings-entries";
import { ClipDetailsSettings } from "../clip-details-settings";
import { type FillerSettingsSection, SETTINGS_SECTIONS } from "../filler-settings-section";
import { useFillerProviders } from "../use-filler-providers";
import { StorageSummary } from "./storage-summary";

// The interval named as the field's own choices name it: the registry preset's label when the value
// is one of them, otherwise the custom interval spelled out.
const downloadIntervalLabel = (value: string, presets: readonly SettingPreset[]): string => {
  const minutes = goDurationMinutes(value);
  const preset = presets.find((p) => goDurationMinutes(p.value) === minutes);
  if (minutes === undefined) return `Every ${value}`;
  if (preset) return preset.label;
  const seconds = minutes * 60;
  if (seconds > 0 && seconds % 86400 === 0) {
    const days = seconds / 86400;
    return `Every ${days} ${days === 1 ? "day" : "days"}`;
  }
  if (seconds > 0 && seconds % 3600 === 0) {
    const hours = seconds / 3600;
    return `Every ${hours} ${hours === 1 ? "hour" : "hours"}`;
  }
  if (seconds > 0 && seconds % 60 === 0) {
    const minutes = seconds / 60;
    return `Every ${minutes} ${minutes === 1 ? "minute" : "minutes"}`;
  }
  return `Every ${value}`;
};

const FillerSettingsTaskSwitcher = ({ section }: { section: FillerSettingsSection }) => {
  const navigate = useNavigate();
  return (
    <Card padding={16}>
      <Stack
        align={{ base: "stretch", sm: "end" }}
        direction={{ base: "column", sm: "row" }}
        gap="3"
        justify={{ base: "start", sm: "between" }}
      >
        <Stack align="start" gap="2">
          <Action
            accessibilityRole="link"
            icon="goBack"
            render={<Link to="/filler/settings" />}
            variant="ghost"
          >
            All filler settings
          </Action>
          <Text as="p" textRole="hint" tone="secondary">
            Jump straight to another task.
          </Text>
        </Stack>
        <Stack minWidth={256}>
          <BrowserSelectControl
            appearance="field"
            label="Filler settings task"
            labelHidden
            onValueChange={(next) =>
              void navigate({ to: "/filler/settings/$section", params: { section: next } })
            }
            options={SETTINGS_SECTIONS.map((item) => ({ label: item.label, value: item.id }))}
            value={section}
          />
        </Stack>
      </Stack>
    </Card>
  );
};

const FillerSettingsIndex = () => (
  <Stack gap="8">
    <Stack align="start" gap="3">
      <Action accessibilityRole="link" icon="goBack" render={<Link to="/filler/manage" />} variant="ghost">
        Manage
      </Action>
      <Stack gap="1">
        <Text as="h2" textRole="title">
          Filler settings
        </Text>
        <Text as="p" textRole="compact" tone="secondary">
          Change how Loomarr finds, prepares, stores, and plays short clips.
        </Text>
      </Stack>
    </Stack>
    {(
      [
        {
          id: "everyday",
          label: "Everyday choices",
          description: "The settings most people are likely to change.",
        },
        {
          id: "advanced",
          label: "Advanced tuning",
          description: "Processing capacity and tools for unusual installations.",
        },
      ] as const
    ).map((group) => (
      <Stack key={group.id} aria-labelledby={`filler-settings-${group.id}`} gap="3" render="section">
        <Stack gap="0.5">
          <Text as="h3" id={`filler-settings-${group.id}`} textRole="heading">
            {group.label}
          </Text>
          <Text as="p" textRole="compact" tone="secondary">
            {group.description}
          </Text>
        </Stack>
        <Grid columns={{ base: 1, md: 2 }} gap="2">
          {SETTINGS_SECTIONS.filter((item) => item.group === group.id).map((item) => (
            <Card borderRadius={8} key={item.id} overflow="hidden">
              <PressableRow render={<Link to="/filler/settings/$section" params={{ section: item.id }} />}>
                <Stack
                  alignSelf="flex-start"
                  flexBasis="0%"
                  flexGrow={1}
                  gap="0.5"
                  minWidth={0}
                  render="span"
                >
                  <Text as="span" textRole="cardLabel">
                    {item.label}
                  </Text>
                  <Text as="span" textRole="hint" tone="secondary">
                    {item.description}
                  </Text>
                </Stack>
                <Stack alignSelf="flex-start" direction="row" marginTop={2} render="span">
                  <Icon decorative glyph={icons.goForward} size="compact" tone="secondary" />
                </Stack>
              </PressableRow>
            </Card>
          ))}
        </Grid>
      </Stack>
    ))}
  </Stack>
);

const FillerSettings = ({ section = "downloads" }: { section?: FillerSettingsSection }) => {
  const entries = useSettingsEntries();
  const providers = useFillerProviders();
  const sourcesQuery = fillerApi.useListFillerSources({ query: { enabled: section === "downloads" } });
  const readinessQuery = fillerApi.useFillerReadiness({ query: { enabled: section === "storage" } });
  const sources = unwrap(sourcesQuery.data, (body) => body.sources) ?? [];
  const storage = unwrap(readinessQuery.data, (body) => body.storage);
  const blocks: (SettingsBlock & { section: FillerSettingsSection })[] = [
    {
      section: "folders",
      group: "filler",
      title: "Clip folders",
      description: "Where clips are stored and how files dropped onto this machine enter the catalog.",
      keys: [
        SettingKey.FillerDir,
        SettingKey.FillerWatchDir,
        SettingKey.FillerSourceFolderEnabled,
        SettingKey.FillerSyncEvery,
      ],
    },
    {
      section: "downloads",
      group: "filler",
      title: "Automatic downloads",
      description:
        "Choose where Loomarr looks for clips, how often, how many each source may add, and how soon new ones take over.",
      keys: [
        SettingKey.FillerSourceAutomatic,
        SettingKey.FillerFetchEvery,
        SettingKey.FillerFetchMaxPerRun,
        SettingKey.FillerFreshness,
        SettingKey.FillerRegionFallback,
      ],
      footer: ({ liveValue }) => {
        const every = liveValue(SettingKey.FillerFetchEvery) || "6h";
        const defaultMax = Math.max(1, Number(liveValue(SettingKey.FillerFetchMaxPerRun)) || 10);
        const activeSources = sources.filter(
          (source) =>
            !source.group &&
            source.configured &&
            source.effectiveEnabled &&
            source.fetchable &&
            providers.find(source.kind)?.fetched &&
            (source.automaticDownloads?.everySeconds ?? 0) > 0,
        );
        const fullCheckMax = activeSources.reduce(
          (total, source) =>
            total +
            (source.automaticDownloads?.mode === "defaults"
              ? defaultMax
              : (source.automaticDownloads?.maxPerCheck ?? defaultMax)),
          0,
        );
        const sourceCount = activeSources.length;
        const presets = entries.find((entry) => entry.key === SettingKey.FillerFetchEvery)?.presets ?? [];
        const cadence =
          goDurationMinutes(every) === 0
            ? "Automatic downloads are off for sources using these defaults."
            : `${downloadIntervalLabel(every, presets)}, each source using these defaults can add up to ${defaultMax} ${defaultMax === 1 ? "clip" : "clips"}.`;
        const round =
          sourceCount === 0
            ? "No enabled sources are currently downloading automatically."
            : `Across ${sourceCount} enabled ${sourceCount === 1 ? "source" : "sources"}, one full check can add up to ${fullCheckMax} ${fullCheckMax === 1 ? "clip" : "clips"}.`;
        return (
          <Card paddingHorizontal={16} paddingVertical={12}>
            <Text as="p" textRole="compact" tone="secondary">
              {cadence} {round}{" "}
              <TextLink render={<Link to="/filler/settings/$section" params={{ section: "storage" }} />}>
                Storage limits
              </TextLink>
            </Text>
          </Card>
        );
      },
    },
    {
      section: "storage",
      group: "filler",
      title: "Storage",
      description:
        "Loomarr limits filler to what your channels need, with some room to spare. Set your own limit only if you want one.",
      keys: [SettingKey.FillerStorageLibraryBudgetGb, SettingKey.FillerFetchMaxCatalogClips],
      footer: <StorageSummary storage={storage} />,
    },
    {
      section: "details",
      group: "filler",
      title: "Clip details",
      description: "Help Loomarr identify when and where a clip was made.",
      keys: [SettingKey.FillerResearchEnabled],
      footer: ({ liveValue, setEdit }) => (
        <ClipDetailsSettings entries={entries} liveValue={liveValue} setEdit={setEdit} />
      ),
    },
    {
      section: "incoming",
      group: "filler",
      title: "Incoming history",
      description: "Choose how long newly ready clips stay visible in Incoming.",
      keys: [SettingKey.FillerIncomingReadyWindow],
      initialAdvanced: true,
    },
    {
      section: "breaks",
      group: "filler",
      title: "Break assembly",
      description:
        "Choose the usual break length and number of clips. Each channel can use its own length and frequency.",
      keys: [SettingKey.FillerBreakDuration, SettingKey.FillerPodMax],
    },
    {
      section: "review",
      group: "filler",
      title: "Clip review",
      description: "Choose which background checks may identify, split, or set aside incoming clips.",
      keys: [
        SettingKey.FillerTranscribeEnabled,
        SettingKey.FillerVisionEnabled,
        SettingKey.FillerAutosplitEnabled,
        SettingKey.FillerAutosplitMinConfidence,
        SettingKey.FillerAutosplitMaxDuration,
      ],
    },
    {
      section: "playback",
      group: "filler",
      title: "Clip eligibility and sound",
      initialAdvanced: true,
      keys: [
        SettingKey.FillerCooldownSeconds,
        SettingKey.FillerMinQuality,
        SettingKey.FillerWeight,
        SettingKey.FillerMinDuration,
        SettingKey.FillerSplitReviewWindow,
        SettingKey.FillerMinClipDuration,
        SettingKey.FillerMaxClipDuration,
        SettingKey.FillerTargetLufs,
      ],
    },
    {
      section: "limits",
      group: "filler",
      title: "Processing limits",
      description: "Choose how much background work Loomarr can do at once.",
      initialAdvanced: true,
      keys: [
        SettingKey.FillerPipelineMaxClips,
        SettingKey.FillerTranscodeMaxPerRun,
        SettingKey.FillerPipelineMaxWhisper,
        SettingKey.FillerPipelineMaxVision,
        SettingKey.FillerPipelineMaxSplitVision,
        SettingKey.FillerPipelineMaxSplits,
        SettingKey.FillerDefectsJudgeLookCents,
        SettingKey.FillerDefectsJudgeDailyCents,
      ],
    },
    {
      section: "tools",
      group: "filler",
      title: "Processing tools",
      initialAdvanced: true,
      description: "Executable and model paths for unusual source installs. The container supplies these.",
      keys: [
        SettingKey.IngestYtdlpPath,
        SettingKey.IngestFFmpegPath,
        SettingKey.IngestTimeout,
        SettingKey.IngestWhisperPath,
        SettingKey.IngestWhisperModel,
      ],
    },
  ];
  return (
    <SettingsPage
      key={section}
      embedded
      title="Filler settings"
      description="Change the defaults here. Individual sources and channels can use their own settings."
      entries={entries}
      blocks={blocks.filter((block) => block.section === section)}
    >
      <FillerSettingsTaskSwitcher section={section} />
    </SettingsPage>
  );
};

export { FillerSettings, FillerSettingsIndex };
