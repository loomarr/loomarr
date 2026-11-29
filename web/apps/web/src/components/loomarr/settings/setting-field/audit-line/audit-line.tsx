import { formatAgo } from "@loomarr/core/format";
import { Reveal, Text } from "@loomarr/design-system";
import type { AuditLineProps } from "./audit-line.type";

// "changed by … · when" (§5 field anatomy). Audit provenance is signal when you're
// auditing, noise at rest — so it's revealed on hover/focus of the field rather than
// costing a permanent line under every control (config-design §5). It stays in the DOM
// (opacity, not conditional render) so it's reachable by keyboard (focus-within) and
// screen readers; the transition is frozen under reduced-motion. Only for a value a
// PERSON set: an env pin or built-in default has no author to name.
const AuditLine = ({ updatedAt, updatedBy, updatedByYou, shown, spansRow }: AuditLineProps) => (
  <Reveal render="p" shown={shown} style={spansRow ? { gridColumn: "span 2 / span 2" } : undefined}>
    <Text as="span" textRole="hint" tone="secondary">
      {/* The server sends a name (never a raw id) and marks the caller's own change (#2736). */}
      {updatedByYou
        ? `Changed by you, ${formatAgo(updatedAt)}`
        : updatedBy
          ? `Changed by ${updatedBy}, ${formatAgo(updatedAt)}`
          : `Changed ${formatAgo(updatedAt)}`}
    </Text>
  </Reveal>
);

export { AuditLine };
