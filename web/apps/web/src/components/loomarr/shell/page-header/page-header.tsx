import { Stack, Text, useFocusLook } from "@loomarr/design-system";
import { type ComponentRef, type Ref, useEffect, useImperativeHandle, useRef, useState } from "react";
import type { PageHeaderProps, PageHeaderTitle } from "./page-header.type";

// The level-one heading. It joins the focus order only while a page has handed it focus, and then
// draws the amber look in place of the browser's ring.
const Title = ({
  children,
  handle,
}: {
  children: PageHeaderProps["title"];
  handle?: Ref<PageHeaderTitle>;
}) => {
  const heading = useRef<ComponentRef<typeof Text>>(null);
  const [held, setHeld] = useState(false);
  const focus = useFocusLook();
  useImperativeHandle(handle, () => ({ focus: () => setHeld(true) }), []);
  // The heading can take focus only once the tab index is on it. If focus doesn't land (the header
  // is hidden at that moment), it lets go, so a later hand-off can try again.
  useEffect(() => {
    if (!held) return;
    heading.current?.focus({ preventScroll: true });
    if (typeof document !== "undefined" && document.activeElement !== heading.current) setHeld(false);
  }, [held]);
  // The amber look is drawn by the box around the heading, a design-system part, so the heading
  // itself carries no inline style.
  return (
    <Stack
      alignSelf="flex-start"
      borderRadius={4}
      outlineColor="$actionFocus"
      outlineOffset={2}
      outlineStyle="solid"
      outlineWidth={held && focus.focused ? 2 : 0}
    >
      <Text
        as="h1"
        textRole="title"
        {...(held
          ? {
              tabIndex: -1,
              onFocus: focus.onFocus,
              onBlur: () => {
                focus.onBlur(undefined);
                setHeld(false);
              },
            }
          : {})}
        ref={heading}
      >
        {children}
      </Text>
    </Stack>
  );
};

// PageHeader is the page-edge seam, not just shared heading typography. It owns the gutter,
// rule and responsive action layout so a route cannot accidentally invent a fourth header.
const PageHeader = ({ title, titleRef, description, status, actions, ...rest }: PageHeaderProps) => (
  <Stack
    align={{ base: "stretch", sm: "start" }}
    borderBottomWidth={1}
    borderColor="$borderDecorative"
    data-page-header=""
    direction={{ base: "column", sm: "row" }}
    flexShrink={0}
    gap="4"
    justify={{ base: "start", sm: "between" }}
    paddingHorizontal={24}
    paddingVertical={16}
    render="header"
    {...rest}
  >
    <Stack flexBasis="0%" flexGrow={1} flexShrink={1} minWidth={0}>
      <Title handle={titleRef}>{title}</Title>
      {description ? (
        <Stack marginTop={4} maxWidth={768}>
          <Text as="p" textRole="compact" tone="secondary">
            {description}
          </Text>
        </Stack>
      ) : null}
      {status}
    </Stack>
    {actions ? (
      <Stack align="center" direction="row" flexShrink={0} gap="2" minWidth={0} wrap>
        {actions}
      </Stack>
    ) : null}
  </Stack>
);

export { PageHeader };
