import type { TaxonDTO } from "@loomarr/api/models/taxonDTO";
import type { TaxonDTOAxis } from "@loomarr/api/models/taxonDTOAxis";

type TaxonomyAxis = TaxonDTOAxis;

// The taxonomy axes, in display order — the independent dimensions a clip is tagged on (§10 V45a).
// Ordered product-first because it is the deepest and most-used. A Record over the generated enum,
// so a new backend axis fails the build here rather than silently missing from every editor.
const DISPLAY_ORDER: Record<TaxonomyAxis, true> = {
  product: true,
  format: true,
  presentation: true,
  seasonal: true,
  "audience-cue": true,
};

const TAXONOMY_AXES = Object.keys(DISPLAY_ORDER) as TaxonomyAxis[];

const isTaxonomyAxis = (value: unknown): value is TaxonomyAxis =>
  typeof value === "string" && Object.hasOwn(DISPLAY_ORDER, value);

// One axis's tags as a list: each under its parent, by label, with how deep it sits. A tag whose
// parent is on another axis, or missing, is a top-level one.
const flattenAxis = (taxa: TaxonDTO[], axis: TaxonomyAxis): Array<{ taxon: TaxonDTO; depth: number }> => {
  const nodes = taxa.filter((taxon) => taxon.axis === axis);
  const slugs = new Set(nodes.map((taxon) => taxon.slug));
  const children = new Map<string, TaxonDTO[]>();
  for (const taxon of nodes) {
    const parent = taxon.parent && slugs.has(taxon.parent) ? taxon.parent : "";
    children.set(parent, [...(children.get(parent) ?? []), taxon]);
  }
  for (const rows of children.values()) rows.sort((a, b) => a.label.localeCompare(b.label));
  const out: Array<{ taxon: TaxonDTO; depth: number }> = [];
  const visit = (parent: string, depth: number) => {
    for (const taxon of children.get(parent) ?? []) {
      out.push({ taxon, depth });
      visit(taxon.slug, depth + 1);
    }
  };
  visit("", 0);
  return out;
};

export type { TaxonomyAxis };
export { flattenAxis, isTaxonomyAxis, TAXONOMY_AXES };
