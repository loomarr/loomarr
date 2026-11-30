import { useEffect, useRef, useState } from "react";

// A retry that works takes the notice (or the error page) away, and the focus on its button with
// it, to the page. Focus goes instead to the Guide's home: the grid's Tab stop, or the page's main
// region (the skip link's target) when no grid is drawn. A viewer who moved focus on keeps it.
//
// Returns the grid's focus request, which counts up each time the grid should take focus.
const useFailureFocus = (failedUp: boolean, gridDrawn: boolean): number => {
  const wasFailedUp = useRef(false);
  const [focusRequest, setFocusRequest] = useState(0);
  useEffect(() => {
    const was = wasFailedUp.current;
    wasFailedUp.current = failedUp;
    if (!was || failedUp) return;
    if (document.activeElement && document.activeElement !== document.body) return;
    if (gridDrawn) setFocusRequest((n) => n + 1);
    else document.getElementById("main-content")?.focus();
  }, [failedUp, gridDrawn]);
  return focusRequest;
};

export { useFailureFocus };
