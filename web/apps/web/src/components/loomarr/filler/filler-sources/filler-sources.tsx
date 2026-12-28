import { formatRelative } from "@loomarr/core/format";
import {
  Action,
  Card,
  Icon,
  icons,
  Stack,
  type StatusTone,
  Surface,
  Text,
  Toggle,
} from "@loomarr/design-system";
import { SearchField } from "@loomarr/design-system/fields";
import { CardAction, CardStatus, ListGroup, RowCard } from "@loomarr/design-system/rows";
import { type ReactNode, useState } from "react";
import type { FillerSourcesProps } from "./filler-sources.type";

const dormant = (source: { effectiveEnabled: boolean }) => !source.effectiveEnabled;
const FILTER_THRESHOLD = 10;
const INITIAL_HEALTHY = 5;
type Source = FillerSourcesProps["sources"][number];
const needsAttention = (source: Source) =>
  source.readiness === "needs_location" ||
  source.readiness === "not_configured" ||
  source.readiness === "out_of_area" ||
  source.readiness === "unavailable";

const sourceSummary = (sources: Source[]) => {
  if (sources.length === 0) return "Nothing added";
  const attention = sources.filter(needsAttention).length;
  const count = `${sources.length} ${sources.length === 1 ? "source" : "sources"}`;
  if (attention === 0) return count;
  return `${count} · ${attention} ${attention === 1 ? "needs" : "need"} attention`;
};

interface SourceListProps {
  sources: Source[];
  sectionLabel: string;
  renderRow: (source: Source) => ReactNode;
  marginTop?: number;
}

// Long lists keep problems visible without letting healthy rows take over the page. Filtering is
// deliberately local to registered rows; the provider finder above this list remains independent.
const SourceList = ({ sources, sectionLabel, renderRow, marginTop }: SourceListProps) => {
  const [expanded, setExpanded] = useState(false);
  const [filter, setFilter] = useState("");
  const scalable = sources.length >= FILTER_THRESHOLD;
  const normalizedFilter = filter.trim().toLocaleLowerCase();
  const filtered = normalizedFilter
    ? sources.filter((source) =>
        [source.target, source.detail, source.uri]
          .filter(Boolean)
          .some((value) => value?.toLocaleLowerCase().includes(normalizedFilter)),
      )
    : sources;
  const attention = filtered.filter(needsAttention);
  const paused = filtered.filter(
    (source) =>
      !needsAttention(source) && (source.readiness === "off" || source.readiness === "provider_off"),
  );
  const healthy = filtered.filter((source) => !needsAttention(source) && !paused.includes(source));
  const ordered = scalable ? [...attention, ...paused, ...healthy] : filtered;
  const visible =
    scalable && !normalizedFilter && !expanded
      ? [...attention, ...paused, ...healthy.slice(0, INITIAL_HEALTHY)]
      : ordered;
  const remaining =
    scalable && !normalizedFilter && !expanded ? Math.max(healthy.length - INITIAL_HEALTHY, 0) : 0;

  return (
    <Stack gap={visible.length > 0 ? "2" : "3"} marginTop={marginTop}>
      {scalable && (
        <Surface backgroundColor="transparent" borderWidth={0} maxWidth={384}>
          <SearchField
            label={`Filter ${sectionLabel} sources`}
            labelHidden
            onChangeText={setFilter}
            placeholder="Filter your sources…"
            value={filter}
          />
        </Surface>
      )}

      {visible.length > 0 ? (
        <ListGroup
          aria-label={sectionLabel === "Your files" ? "Your file sources" : `Sources under ${sectionLabel}`}
        >
          {visible.map(renderRow)}
        </ListGroup>
      ) : (
        <Text as="p" textRole="compact" tone="secondary">
          No sources match your filter.
        </Text>
      )}

      {remaining > 0 && (
        <Stack direction="row">
          <Action
            accessibilityLabel={`Show ${remaining} more under ${sectionLabel}`}
            onPress={() => setExpanded(true)}
            variant="ghost"
          >
            {`Show ${remaining} more`}
          </Action>
        </Stack>
      )}
      {scalable && expanded && !normalizedFilter && (
        <Stack direction="row">
          <Action
            accessibilityLabel={`Show fewer under ${sectionLabel}`}
            onPress={() => setExpanded(false)}
            variant="ghost"
          >
            Show fewer
          </Action>
        </Stack>
      )}
    </Stack>
  );
};

// A calm read of source policy. Provider headings already say what each remote is, so rows do not
// repeat that information with coloured type chips or nested cards.
const FillerSources = ({
  sources,
  onSelect,
  selectedId,
  onToggleEnabled,
  toggling,
  onToggleProvider,
  togglingProvider,
  renderProviderSetup,
  renderLocalSetup,
  descriptions = [],
  error,
  now,
}: FillerSourcesProps) => {
  const childrenByProvider = new Map<string, typeof sources>();
  for (const source of sources) {
    if (!source.parentId) continue;
    childrenByProvider.set(source.parentId, [...(childrenByProvider.get(source.parentId) ?? []), source]);
  }
  const providers = sources.filter((source) => source.group);
  // A provider's row carries its operator-facing name, which its paused children quote.
  const providerRowsByID = new Map(providers.map((provider) => [provider.id, provider]));
  const localSources = sources.filter((source) => !source.group && !source.parentId);
  const realSources = sources.filter((source) => !source.group);
  const needsLocation = realSources.some((source) => source.actions.includes("set_location"));

  const row = (source: (typeof sources)[number]) => {
    const name = source.id === "folder" ? "Drop folder" : source.target;
    const counts = [
      source.incoming > 0
        ? `${source.count} ready`
        : `${source.count} ${source.count === 1 ? "clip" : "clips"}`,
      ...(source.incoming > 0 ? [`${source.incoming} being checked`] : []),
      ...(source.lastCheckedAt ? [`checked ${formatRelative(source.lastCheckedAt, now)}`] : []),
    ].join(" · ");
    // The row's one status: what needs the operator, else off, else ready.
    const health: { label: string; tone: StatusTone } =
      source.readiness === "not_configured"
        ? { label: "Add details", tone: "warn" }
        : source.readiness === "needs_location" && !needsLocation
          ? { label: "Location needed", tone: "warn" }
          : source.readiness === "out_of_area"
            ? { label: "Not used here", tone: "warn" }
            : source.readiness === "unavailable"
              ? { label: "Needs attention", tone: "warn" }
              : dormant(source)
                ? { label: "Off", tone: "off" }
                : { label: "Ready", tone: "ok" };
    const detail =
      source.readiness === "provider_off"
        ? `Paused with ${providerRowsByID.get(source.parentId ?? "")?.target ?? source.kind}. Existing clips stay here.`
        : dormant(source)
          ? "Paused. Existing clips stay in your library."
          : source.id === "folder"
            ? source.configured
              ? source.target
              : "Choose a folder for files you add yourself."
            : source.detail;
    const meta = [
      <CardStatus key="status" label={health.label} tone={health.tone} />,
      ...(dormant(source) ? [] : [counts]),
      ...(detail ? [detail] : []),
      ...(source.readiness === "ready" && source.locationSource === "source" && source.effectiveCountry
        ? [source.effectiveCountry]
        : []),
      ...(source.switchedOnFor
        ? [source.switchedOnFor === "place" ? "For your area" : "For your channels"]
        : []),
      ...(source.license ? [source.license] : []),
    ];
    const lead = source.parentId ? (
      <Icon decorative glyph={icons.archive} size="default" tone="muted" />
    ) : (
      <Icon decorative glyph={icons.folder} size="default" tone="muted" />
    );
    return (
      <Stack
        align="center"
        // Raised, not elevated: RowCard's lead disc is surfaceElevated and would vanish on it.
        backgroundColor={selectedId === source.id ? "surfaceRaised" : undefined}
        direction="row"
        gap="inline"
        key={source.id}
        paddingLeft={8}
      >
        {onToggleEnabled && source.switchable && (
          <Toggle
            kind="switch"
            id={`source-use-${source.id}`}
            label={`Use ${source.target}`}
            labelHidden
            checked={source.enabled}
            disabled={
              toggling != null ||
              !source.providerEnabled ||
              (source.parentId != null && togglingProvider === source.kind)
            }
            onCheckedChange={(checked) => onToggleEnabled(source.id, checked)}
          />
        )}
        <Stack flexBasis="0%" flexGrow={1} minWidth={0}>
          <RowCard
            action={
              onSelect ? (
                <CardAction
                  accessibilityLabel={`Manage ${name}`}
                  attention={health.tone === "warn"}
                  onPress={() => onSelect(source)}
                >
                  Manage
                </CardAction>
              ) : undefined
            }
            lead={lead}
            meta={meta}
            title={name}
          />
        </Stack>
      </Stack>
    );
  };

  return (
    <Stack gap="section">
      <Stack align="start" direction="row" gap="4" wrap>
        <Stack flexBasis="0%" flexGrow={1} gap="1" minWidth={0}>
          <Text as="h2" strong textRole="cardLabel">
            Where filler comes from
          </Text>
          <Stack maxWidth={576}>
            <Text as="p" textRole="compact" tone="secondary">
              Add sources once and Loomarr checks them for you. Turning one off does not remove clips already
              added.
            </Text>
          </Stack>
        </Stack>
        <Text as="span" flexShrink={0} numberOfLines={1} textRole="hint" tone="secondary">
          {`${realSources.filter((source) => source.ready).length} of ${realSources.length} ready`}
        </Text>
      </Stack>

      {needsLocation && (
        <Card borderRadius={8} paddingHorizontal={16} paddingVertical={12} tone="caution">
          <Stack align="center" direction="row" gap="control" justify="between" wrap>
            <div>
              <Text as="p" textRole="cardLabel" tone="primary">
                Add your location
              </Text>
              <Text as="p" textRole="compact" tone="secondary">
                Loomarr uses it to choose sources that fit your area.
              </Text>
            </div>
            <Action accessibilityRole="link" render={<a href="/settings/access" />} variant="outline">
              Set location
            </Action>
          </Stack>
        </Card>
      )}

      {error && (
        <Text as="p" textRole="compact" tone="danger">
          {error}
        </Text>
      )}

      {(localSources.length > 0 || renderLocalSetup) && (
        <Stack
          aria-labelledby="local-filler-sources"
          borderColor="borderDecorative"
          borderTopWidth={1}
          gap={renderLocalSetup ? "4" : "2"}
          paddingTop={20}
          render="section"
        >
          <Stack align="start" direction="row" gap="4" justify="between">
            <Stack gap="1" minWidth={0}>
              <Text as="h3" id="local-filler-sources" textRole="cardLabel" tone="primary">
                Your files
              </Text>
              <Text as="p" textRole="compact" tone="secondary">
                Folders and media-server libraries you already manage.
              </Text>
            </Stack>
            <Text as="span" flexShrink={0} textRole="hint" tone="secondary">
              {sourceSummary(localSources)}
            </Text>
          </Stack>

          {renderLocalSetup && <div>{renderLocalSetup}</div>}
          {localSources.length > 0 && (
            <SourceList sources={localSources} sectionLabel="Your files" renderRow={row} />
          )}
        </Stack>
      )}

      {providers.map((provider) => {
        const children = childrenByProvider.get(provider.id) ?? [];
        const providerBodyOpen = provider.enabled && togglingProvider !== provider.kind;
        return (
          <Stack
            key={provider.id}
            aria-labelledby={`provider-${provider.kind}`}
            borderColor="borderDecorative"
            borderTopWidth={1}
            paddingTop={20}
            render="section"
          >
            <Stack align={{ base: "stretch", sm: "start" }} direction={{ base: "column", sm: "row" }} gap="4">
              <Stack flexBasis="0%" flexGrow={1} flexShrink={1} minWidth={0}>
                <Text as="h3" id={`provider-${provider.kind}`} textRole="cardLabel" tone="primary">
                  {provider.target}
                </Text>
                <Stack marginTop={4}>
                  <Text as="p" textRole="compact" tone="secondary">
                    {!provider.enabled
                      ? `${provider.target} is paused. Sources and clips stay saved.`
                      : descriptions.find((description) => description.id === provider.kind)?.blurb}
                  </Text>
                </Stack>
              </Stack>
              <Stack align="center" direction="row" gap="3" marginLeft="auto">
                <Text as="span" textRole="hint" tone="secondary">
                  {sourceSummary(children)}
                </Text>
                {onToggleProvider && (
                  <Toggle
                    kind="switch"
                    id={`provider-use-${provider.kind}`}
                    label={`Use ${provider.target}`}
                    labelHidden
                    checked={provider.enabled}
                    disabled={togglingProvider != null}
                    onCheckedChange={(checked) => onToggleProvider(provider.kind, checked)}
                  />
                )}
              </Stack>
            </Stack>

            {/* Folded, not unmounted: a paused provider's children keep their saved switches. */}
            <div hidden={!providerBodyOpen}>
              {renderProviderSetup?.(provider)}

              {children.length > 0 ? (
                <SourceList
                  marginTop={12}
                  sources={children}
                  sectionLabel={provider.target}
                  renderRow={row}
                />
              ) : (
                <Stack marginTop={12}>
                  <Text as="p" textRole="hint" tone="secondary">
                    Nothing added yet.
                  </Text>
                </Stack>
              )}
            </div>
          </Stack>
        );
      })}
    </Stack>
  );
};

export { FillerSources };
