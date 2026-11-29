import type { ProcessRunView } from "@loomarr/api/models/processRunView";
import { useVirtualizer } from "@tanstack/react-virtual";
import { useRef } from "react";

const VIRTUAL_VIEWPORT = { width: 352, height: 640 };

const observeVirtualRect = (
  instance: { scrollElement: Element | Window | null },
  callback: (rect: { width: number; height: number }) => void,
) => {
  const element = instance.scrollElement;
  if (!(element instanceof Element)) return;
  const report = () => {
    const rect = element.getBoundingClientRect();
    callback({
      width: rect.width || VIRTUAL_VIEWPORT.width,
      height: rect.height || VIRTUAL_VIEWPORT.height,
    });
  };
  report();
  if (typeof ResizeObserver === "undefined") return;
  const observer = new ResizeObserver(report);
  observer.observe(element);
  return () => observer.disconnect();
};

// Called above the list's loading, empty and error states: the virtualizer outlives the list
// element, so a list that comes back keeps its scroll position.
const useProcessVirtualizer = (runs: ProcessRunView[]) => {
  const listRef = useRef<HTMLDivElement>(null);
  const virtualizer = useVirtualizer({
    count: runs.length,
    getScrollElement: () => listRef.current,
    getItemKey: (index) => runs[index]?.id ?? index,
    estimateSize: () => 76,
    overscan: 6,
    initialRect: VIRTUAL_VIEWPORT,
    observeElementRect: observeVirtualRect,
  });
  return { listRef, virtualizer };
};

export { useProcessVirtualizer };
