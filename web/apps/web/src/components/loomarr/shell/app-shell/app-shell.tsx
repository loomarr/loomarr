import {
  Action,
  BrandLockup,
  Icon,
  icons,
  PressableRow,
  SkipLink,
  Stack,
  Text,
  Tooltip,
} from "@loomarr/design-system";
import { SearchButton } from "@loomarr/ui";
import { Link, useLocation } from "@tanstack/react-router";
import { lazy, Suspense } from "react";
import { channelNavHighlight } from "@/components/loomarr/shell/channel-nav-highlight";
import { commandShortcutAria, commandShortcutLabel } from "@/lib/platform";
import { usePhoneWidth } from "@/lib/use-phone-width";
import type { AppShellProps, NavItem, NavTo, WatchNavItem } from "./app-shell.type";

// Lazy, not a static import: PhoneBottomBar is @loomarr/design-system's only consumer of
// TabBar/BottomSheet, which only ever render below `md`. A static import here made AppShell —
// eager for every route — the thing that kept those components (and the primitives chunk they
// pull in) live, tripping scripts/check-fe-bundle.mjs's 1 MiB initial-JS budget even on desktop,
// which never mounts the bar at all. Splitting also needed the package itself marked
// `"sideEffects": false` (web/packages/design-system/package.json): without it, the bundler kept
// index.ts's `export { TabBar } from "./src/tab-bar"` alive for every importer of the package root
// — including main.tsx's eager `LoomarrProvider` — regardless of which specific export a given
// call site used, so the lazy boundary alone changed nothing until that flag let it tree-shake per
// binding.
const PhoneBottomBar = lazy(() =>
  import("../phone-bottom-bar").then((module) => ({ default: module.PhoneBottomBar })),
);

// The phone's top row with Search (#2751), lazy for the same reason: its DS Action renders only
// below `md`.
const PhoneHeader = lazy(() => import("../phone-header").then((module) => ({ default: module.PhoneHeader })));

// The ios `TabBar`'s own measured height (web always renders that idiom) — holding this row open
// while the chunk loads keeps the Guide's docked strip (#1795) from jumping up and back down.
const PHONE_BOTTOM_BAR_HEIGHT = 49;
// The phone header's height: one 48px touch target plus its 1px bottom rule.
const PHONE_HEADER_HEIGHT = 49;

// AppShell — the broadcast-console frame (frontend-design §3). Nav rail + ⌘K entry
// + user menu; content renders in `children`. Admin-only sections are gated by
// `isAdmin` (wired to /v1/auth/me in phase 13.3). The `onair` brand dot nods to
// the product soul; nostalgia stays in the margins (§1).
// TWO AUTHORED NAVS, not one list filtered by role (§12).
//
// A role filter (`NAV.filter(i => !i.admin || isAdmin)`) can only ever present a member with
// the admin's product minus some entries. A member is not a diminished admin — they arrive to
// watch and to ask for things — and the same routes need DIFFERENT NAMES for them
// (`/settings/notifications` is "Notifications"). A filter cannot rename, so it cannot express
// the right IA.
const ADMIN_NAV: NavItem[] = [
  // Home leads the admin rail, named and drawn as in the #1659 web mock (its screen id is still
  // `dashboard`, and so is the route, so bookmarks keep working).
  { to: "/dashboard", label: "Home", icon: "home" },
  // Guide IS the channels surface (headed "Channels"): "what do I have" and "what is on" are
  // one grid. The grid carries the origination affordance the mock specifies — `✦ Add a channel`
  // in its header — so `/channels` and `/suggest` are redirects here rather than doors of their
  // own. `Suggest` needs no admin entry because that
  // exact describe→approve path is inline on this page; the MEMBER nav keeps it, since members
  // have no Guide-header affordance. Seven entries, matching the v2 mock's `navDefs`.
  { to: "/guide", label: "Guide", icon: "schedule" },
  // The titles Loomarr found in its media folders (#2151 decision 22, design/library).
  { to: "/library", label: "Library", icon: "library" },
  { to: "/requests", label: "Requests", icon: "requests" },
  { to: "/filler", label: "Filler", icon: "filler" },
  { to: "/people", label: "People", icon: "people" },
  { to: "/settings", label: "Settings", icon: "settings" },
  { to: "/help", label: "Help", icon: "help" },
];

// The member's four. Same routes, named for what a member is doing with them — and the
// admin-only surfaces are absent entirely rather than present-and-greyed, because a rail of
// dead entries advertises a product they cannot use.
// THREE, not the four §12 recorded pre-fold. `Request a channel` was a nav entry only while
// `/suggest` was a separate page; it folded into the Guide header, where members get the same
// affordance (labelled "Request a channel" for them — it is the only origination door in the
// app, so a member who cannot reach it cannot ask for anything). Listing it again here would
// be a second link to /guide: a duplicate React key and two entries highlighting active at
// once, not an IA choice. The verb lives on the surface it acts on.
//
// Home leads it too (#1659): the member Home carries no machine state, which is what §11 kept
// from members.
const MEMBER_NAV: NavItem[] = [
  { to: "/dashboard", label: "Home", icon: "home" },
  { to: "/guide", label: "Guide", icon: "schedule" },
  // The titles, read-only (#4476): a member browses the wall, a title's page and Collections.
  { to: "/library", label: "Library", icon: "library" },
  { to: "/requests", label: "Requests", icon: "requests" },
  { to: "/settings/notifications", label: "Notifications", icon: "settings" },
  { to: "/help", label: "Help", icon: "help" },
];

// Watch's rail position (#1817 item 3, decision X2, matching the #1839 phone-bottom-bar draft):
// second, right after Home, in BOTH authored lists — inserted here rather than in ADMIN_NAV/
// MEMBER_NAV themselves because its presence depends on `watchChannelId`, not role.
const navItemsFor = (isAdmin: boolean, watchChannelId: string | undefined): (NavItem | WatchNavItem)[] => {
  const base = isAdmin ? ADMIN_NAV : MEMBER_NAV;
  if (watchChannelId === undefined) return base;
  const watch: WatchNavItem = {
    to: "/watch/$id",
    channelId: watchChannelId,
    label: "Watch",
    icon: "play",
  };
  return [base[0], watch, ...base.slice(1)].filter(
    (item): item is NavItem | WatchNavItem => item !== undefined,
  );
};

const MAIN_ID = "main-content";

// `main` scrolls only when its content overflows, and the scroll stops at its end.
const MAIN_SCROLL = { overflow: "auto", overscrollBehavior: "contain" } as const;

// The link is the row's frame: the current-page edge is positioned against its left side.
const ROW_FRAME = { position: "relative" } as const;

const AppShell = ({
  children,
  banner,
  isAdmin = true,
  userName = "Operator",
  serverVersion,
  badges,
  onOpenCommand,
  onLogout,
  watchChannelId,
}: AppShellProps) => {
  // Below `md`, the rail is gone in favour of PhoneBottomBar (#1785, Alt A): a flex column with
  // the bar as a normal last row, not `position: fixed`, so it reserves real layout space and the
  // Guide's own docked strip (#1795) naturally ends up above it rather than needing a manual inset.
  const phoneWidth = usePhoneWidth();
  // Decision X2 (critique row 5): any channel's `/watch/$id` player highlights Watch; any of its management
  // tabs (Info/Programming/Filler/Danger) highlight Guide instead, so one channel never lights two
  // rail items. `channelNavHighlight` is the one place that rule lives — shared with PhoneBottomBar.
  const { pathname } = useLocation();
  const highlight = channelNavHighlight(pathname);
  const accountInitials = userName.slice(0, 2).toUpperCase();
  const versionTextStyle = { color: "inherit" } as const;
  // The footer's version line, inside a link to About for an admin and plain text for a member.
  const versionLabel = (
    <>
      <Icon decorative glyph={icons.info} size="compact" tone="inherit" />
      <Text as="span" numberOfLines={1} style={versionTextStyle} textRole="mono">
        {isAdmin ? serverVersion : `Loomarr ${serverVersion}`}
      </Text>
    </>
  );
  return (
    // A fixed height with hidden overflow, not a minimum height. With only a MINIMUM the shell grows
    // to fit its content, so every flexing scroll region inside it inherits an
    // unbounded height and never becomes a scroll viewport — the page scrolls instead. That is
    // invisible on short pages and breaks anything that needs a real viewport: the Guide's
    // virtualizer measured an 11,000px "viewport" and dutifully mounted all 200 rows.
    <Stack
      backgroundColor="$surfaceCanvas"
      // The same hook that mounts the phone header and bottom bar, so the two cannot disagree.
      direction={phoneWidth ? "column" : "row"}
      height="100vh"
      overflow="hidden"
    >
      {/* WCAG 2.4.1: the rail puts nine-plus stops before any page content, so the first Tab stop
          jumps past it. Absolute, so it never takes a grid cell; visible only while focused. */}
      <SkipLink href={`#${MAIN_ID}`}>Skip to content</SkipLink>
      {/* Hidden below `md`, not a width that collapses to icons: below `md` the rail is replaced
          outright by PhoneBottomBar, not shrunk — that collapse is what this PR removes. */}
      <Stack
        backgroundColor="$surfaceRaised"
        borderColor="$borderDecorative"
        borderRightWidth={1}
        gap="1"
        hidden={{ base: true, md: false }}
        paddingHorizontal={12}
        paddingVertical={16}
        render="aside"
        width={224}
      >
        <Stack aria-label="Primary" gap="1" render="nav" width={224}>
          <Stack marginBottom={16} paddingHorizontal={8}>
            <Stack align="start">
              <BrandLockup size="small" />
            </Stack>
          </Stack>

          {/* The shell's search is the SearchField's press-only form (maintainer: field look, as a
              button): a press opens the command search, and the shortcut hint says how to reach it
              from the keyboard. */}
          <Stack marginBottom={8}>
            <SearchButton
              hint={commandShortcutLabel()}
              keyShortcuts={commandShortcutAria()}
              onPress={() => onOpenCommand?.()}
              placeholder="Search…"
            />
          </Stack>

          {navItemsFor(isAdmin, watchChannelId).map((item) => {
            const { label, icon } = item;
            // Watch and Guide override TanStack's own path-match active state (`data-status`):
            // Watch's href always points at ONE channel, but any channel's /watch/$id route must light
            // it, and Guide must stay lit while the URL has already moved on to a management tab.
            // Every other item keeps the plain automatic match, and so does Guide off a channel route:
            // forcing it to `false` there left /guide itself with no current item.
            const forcedActive =
              item.to === "/watch/$id"
                ? highlight === "watch"
                : item.to === "/guide" && highlight !== undefined
                  ? highlight === "guide"
                  : undefined;
            // "You are here" is neutral, as on the phone bar (#1909 Q1): elevated fill, foreground
            // text at 500 and a 2px foreground edge. Amber is focus only.
            const isCurrent = ({ isActive }: { isActive: boolean }) => forcedActive ?? isActive;
            // The label is the compact role, at the role's strong weight while "you are here".
            const content = (current: boolean) => (
              <>
                {current && (
                  <Stack
                    aria-hidden
                    backgroundColor="$contentPrimary"
                    bottom={0}
                    left={0}
                    position="absolute"
                    top={0}
                    width={2}
                  />
                )}
                <Icon
                  decorative
                  glyph={icons[icon]}
                  size="compact"
                  tone={current ? "content" : "secondary"}
                />
                <Text as="span" strong={current} textRole="compact" tone={current ? "primary" : "secondary"}>
                  {label}
                </Text>
                {/* The v2 mock hangs a `suggest` count off the entry whose surface holds work
                    waiting on the viewer. Absent at zero: a permanent "0" would train the eye to
                    ignore it. Watch has no badge key (its `to` isn't a stable `NavTo` literal). */}
                {item.to !== "/watch/$id" && (badges?.[item.to] ?? 0) > 0 && (
                  <Stack
                    borderRadius={999}
                    marginLeft="auto"
                    paddingHorizontal={7}
                    paddingVertical={1}
                    render="span"
                    style={{ backgroundColor: "var(--color-suggest-tint-15)" }}
                  >
                    <Text as="span" data-testid={`nav-badge-${item.to}`} textRole="mono" tone="suggest">
                      {badges?.[item.to]}
                    </Text>
                  </Stack>
                )}
              </>
            );
            return item.to === "/watch/$id" ? (
              <PressableRow
                key={`watch-${item.channelId}`}
                aria-current={forcedActive ? "page" : undefined}
                render={<Link to="/watch/$id" params={{ id: item.channelId }} style={ROW_FRAME} />}
                selected={isCurrent}
              >
                {(state) => content(isCurrent(state))}
              </PressableRow>
            ) : (
              <PressableRow
                aria-current={forcedActive ? "page" : undefined}
                key={item.to}
                render={<Link to={item.to} style={ROW_FRAME} />}
                selected={isCurrent}
              >
                {(state) => content(isCurrent(state))}
              </PressableRow>
            );
          })}
        </Stack>

        {serverVersion && (
          <Tooltip content={`Loomarr ${serverVersion}`} side="right">
            {isAdmin ? (
              <Stack marginTop="auto" minWidth={0}>
                <PressableRow
                  aria-label={`Loomarr ${serverVersion} — About`}
                  // The member's plain version line below sits at the same 12/6, so the two agree.
                  inset={{ x: 12, y: 6 }}
                  render={<Link to="/settings/system/about" />}
                >
                  <Text as="span" textRole="mono" tone="secondary">
                    <Stack align="center" direction="row" flexShrink={1} gap="2" minWidth={0} render="span">
                      {versionLabel}
                    </Stack>
                  </Text>
                </PressableRow>
              </Stack>
            ) : (
              <Stack
                align="center"
                direction="row"
                flexShrink={1}
                gap="inline"
                marginTop="auto"
                minWidth={0}
                paddingHorizontal={12}
                paddingVertical={6}
                render="span"
              >
                <Text as="span" textRole="mono" tone="secondary">
                  {versionLabel}
                </Text>
              </Stack>
            )}
          </Tooltip>
        )}

        <Stack
          borderColor="borderDecorative"
          borderTopWidth={1}
          direction="row"
          gap="inline"
          marginTop={serverVersion ? 4 : "auto"}
          paddingHorizontal={8}
          paddingTop={12}
        >
          {/* The footer identity is the way into Your account (§11) — where the mock puts
              it, and where someone looks for "my settings" rather than the app's. Not a
              NAV item: it isn't a section of the app, it's you. */}
          <Stack flexBasis="0%" flexGrow={1} flexShrink={1} minWidth={0}>
            <PressableRow
              // The name holds every visible word, the avatar initials included (WCAG 2.5.3).
              aria-label={`Your account: ${accountInitials} ${userName}`}
              // Tight, so the avatar lines up under the rail's icons and the footer stays compact.
              inset={{ x: 4, y: 4 }}
              render={<Link to="/account" />}
            >
              <Stack align="center" direction="row" gap="2" minWidth={0}>
                <Stack
                  align="center"
                  backgroundColor="$surfaceElevated"
                  borderRadius={999}
                  flexShrink={0}
                  height={28}
                  justify="center"
                  width={28}
                >
                  <Text as="span" textRole="mono" tone="primary">
                    {/* The trailing space is collapsed on screen; axe joins sibling text with nothing
                      between, so "KB" + "Kira" would otherwise read as one word against the label. */}
                    {accountInitials}{" "}
                  </Text>
                </Stack>
                <Text as="span" numberOfLines={1} textRole="compact" tone="secondary">
                  {userName}
                </Text>
              </Stack>
            </PressableRow>
          </Stack>
          {onLogout && (
            <Tooltip content="Sign out">
              <Action compact icon="signOut" layout="icon" onPress={onLogout} variant="ghost">
                Sign out
              </Action>
            </Tooltip>
          )}
        </Stack>
      </Stack>

      {/* A flex column, not a plain block. A block child is not a flex item, so a page that
          flexes to fill the viewport gets no constraint from here and grows to its content
          instead, which silently turns any inner scroll region into a non-scrolling div. A
          Stack's zero minimum height lets this shrink below its content so the OVERFLOW lands
          on the region that asked for it. */}
      {/* `tabIndex={-1}` so the skip link moves focus here, not just the scroll position. */}
      {/* The banner slot sits ABOVE `main`, in a column with it, so its height comes out of main's
          viewport instead of being added to main's scrollable content (a second scroller at phone
          width). Containing the overscroll stops a scroll that reaches main's end from chaining into
          the document and dragging the whole shell off-screen. */}
      <Stack flexBasis="0%" flexGrow={1} flexShrink={1}>
        {/* Below `md` the rail and its Search button are gone, so Search moves to a header row,
            top right on every page (#2751). It opens the same search the rail's button does. */}
        {phoneWidth && (
          <Suspense
            fallback={<div data-testid="phone-header-placeholder" style={{ height: PHONE_HEADER_HEIGHT }} />}
          >
            <PhoneHeader onOpenSearch={onOpenCommand} />
          </Suspense>
        )}
        {banner}
        <Stack
          flexBasis="0%"
          flexGrow={1}
          flexShrink={1}
          id={MAIN_ID}
          outlineStyle="none"
          render="main"
          style={MAIN_SCROLL}
          tabIndex={-1}
        >
          {children}
        </Stack>
      </Stack>
      {/* Below `md`, PhoneBottomBar takes this row (#1785): a normal flex sibling of `main`, not
          `position: fixed`, so it reserves real space rather than floating over content. Lazy
          (above): the Suspense fallback holds that row at the bar's own height so layout doesn't
          jump once the design-system chunk finishes loading. A `<nav aria-label="Primary">`
          landmark wraps it — matching the rail's own landmark name — since the rail's `<nav>`
          is `hidden` below `md`, not removed from PhoneBottomBar's side: without this, phone
          width has no "Primary" navigation landmark at all. `TabBar`'s own `role="tablist"` stays
          inside it; a landmark wrapping a widget is an ordinary ARIA pattern. */}
      {phoneWidth && (
        <nav aria-label="Primary">
          <Suspense
            fallback={
              <div data-testid="phone-bottom-bar-placeholder" style={{ height: PHONE_BOTTOM_BAR_HEIGHT }} />
            }
          >
            <PhoneBottomBar badges={badges} isAdmin={isAdmin} watchChannelId={watchChannelId} />
          </Suspense>
        </nav>
      )}
    </Stack>
  );
};

// The paths of the main nav for a role, for warming their routes. Read from the authored lists
// above so the warmed set cannot drift from what the rail shows.
const navPaths = (isAdmin: boolean): NavTo[] => (isAdmin ? ADMIN_NAV : MEMBER_NAV).map((item) => item.to);

export { AppShell, navPaths };
