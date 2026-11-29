import type { ProcessRunView } from "@loomarr/api/models/processRunView";
import type { StatusTone } from "@loomarr/design-system";

const formatTime = (millis?: number) =>
  millis
    ? new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(
        new Date(millis),
      )
    : "—";

const tone = (status: ProcessRunView["status"]): StatusTone => {
  if (status === "failed") return "error";
  if (status === "running") return "warn";
  if (status === "succeeded") return "ok";
  return "off";
};

export { formatTime, tone };
