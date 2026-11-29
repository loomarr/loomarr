import type { Intent } from "@loomarr/api/models/intent";

const catalogDecision = (disposition: string, reason: string) => {
  if (disposition === "selected") return "Included in the original suggestions";
  if (disposition === "alternate") return "Kept as a backup";
  const reasons: Record<string, string> = {
    not_selected: "Considered, but not chosen",
    not_surfaced: "Loomarr couldn't confirm this title",
    no_relevance_evidence: "Loomarr couldn't confirm that it fits your request",
    malformed_id: "Could not identify this title reliably",
    over_ceiling: "Outside the audience limit",
    never: "Excluded by your preferences",
    validation_dropped: "Did not pass the final title checks",
    rationale_rejects: "Considered, but its own reason ruled it out",
    tone_mismatch: "Doesn't match the mood you asked for",
  };
  return reasons[reason] ?? "Not included in the suggestions";
};

const availabilitySummary = (selected: number, ready: number, missing: number) => {
  const titles = `${selected} ${selected === 1 ? "title" : "titles"}`;
  if (selected === 0) return "No titles selected";
  if (missing === 0) return `${titles} · all in your library`;
  if (ready === 0) return `${titles} · ${missing} will be added`;
  return `${titles} · ${ready} in your library · ${missing} will be added`;
};

// The request beyond its description, as label and value pairs; unset fields are left out.
const requestDetails = (intent: Intent) =>
  (
    [
      intent.era ? (["Era", intent.era] as const) : null,
      intent.tone ? (["Tone", intent.tone] as const) : null,
      intent.runtimeTargetMin ? (["Target length", `${intent.runtimeTargetMin} minutes`] as const) : null,
      intent.maxAcquisitions ? (["New title limit", String(intent.maxAcquisitions)] as const) : null,
      intent.mustInclude?.length ? (["Must include", intent.mustInclude.join(", ")] as const) : null,
      intent.mustExclude?.length ? (["Must exclude", intent.mustExclude.join(", ")] as const) : null,
    ] as Array<readonly [string, string] | null>
  ).filter((detail): detail is readonly [string, string] => detail !== null);

export { availabilitySummary, catalogDecision, requestDetails };
