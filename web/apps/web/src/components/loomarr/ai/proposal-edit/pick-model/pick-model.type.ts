import type { ProposalItem } from "@loomarr/api/models/proposalItem";

type PickKind = "ready" | "missing";
type Keyed = { item: ProposalItem; key: string; kind: PickKind };

export type { Keyed, PickKind };
