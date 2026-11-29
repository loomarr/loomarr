import type { ComponentPropsWithoutRef, ReactNode, Ref } from "react";

/** Puts focus on the page's title, for a page that has nothing else left to hold it. */
interface PageHeaderTitle {
  focus: () => void;
}

// The header is a design-system Stack, so it takes the few attributes a page names it by, not every
// DOM attribute a <header> could carry.
interface PageHeaderProps
  extends Pick<ComponentPropsWithoutRef<"header">, "aria-label" | "aria-labelledby" | "id"> {
  /** The page's only level-one heading. */
  title: ReactNode;
  /** The title takes focus through this, and is focusable only while it holds it. */
  titleRef?: Ref<PageHeaderTitle>;
  /** Short context that explains what the page owns. */
  description?: ReactNode;
  /** A live status line under the description, such as Filler's watch line. It brings its own
   * element and top margin, since a block can't sit inside the description's paragraph. */
  status?: ReactNode;
  /** Page-level controls or status. They stack below the copy on narrow screens. */
  actions?: ReactNode;
}

export type { PageHeaderProps, PageHeaderTitle };
