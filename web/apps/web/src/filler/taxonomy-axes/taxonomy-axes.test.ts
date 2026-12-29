import { TaxonDTOAxis } from "@loomarr/api/models/taxonDTOAxis";
import { describe, expect, it } from "vitest";
import { flattenAxis, isTaxonomyAxis, TAXONOMY_AXES } from "./taxonomy-axes";

describe("taxonomy axes", () => {
  it("lists every generated axis once, product first", () => {
    expect(TAXONOMY_AXES).toEqual(["product", "format", "presentation", "seasonal", "audience-cue"]);
    expect([...TAXONOMY_AXES].sort()).toEqual(Object.values(TaxonDTOAxis).sort());
  });

  it("recognises only axis slugs", () => {
    expect(isTaxonomyAxis("seasonal")).toBe(true);
    expect(isTaxonomyAxis("audience")).toBe(false);
    expect(isTaxonomyAxis("toString")).toBe(false);
    expect(isTaxonomyAxis(undefined)).toBe(false);
  });

  it("lists an axis's tags under their parents, by label", () => {
    const taxon = (slug: string, parent = "", axis: TaxonDTOAxis = "product") => ({
      assertedClips: 0,
      axis,
      label: slug,
      matchedClips: 0,
      parent,
      slug,
      storedClips: 0,
    });
    const taxa = [taxon("toys"), taxon("dolls", "toys"), taxon("food"), taxon("orphan", "gone")];
    const rows = flattenAxis([...taxa, taxon("jingle", "", "format")], "product");
    expect(rows.map(({ taxon: { slug }, depth }) => [slug, depth])).toEqual([
      ["food", 0],
      ["orphan", 0],
      ["toys", 0],
      ["dolls", 1],
    ]);
  });
});
