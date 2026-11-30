import { describe, expect, it } from "vitest";
import { fieldTable } from "../field-table";

interface Sample {
  name: string;
  count: number;
  live: boolean;
  tags: string[];
  note?: string;
}

const problems = fieldTable<Sample>({
  name: "string",
  count: "number",
  live: "boolean",
  tags: "array",
  note: "string?",
});
const good = { name: "a", count: 1, live: false, tags: [] };

describe("fieldTable", () => {
  it("passes a value with every listed field, ignoring unlisted ones", () => {
    expect(problems({ ...good, extra: 1 })).toEqual([]);
    expect(problems({ ...good, note: "n" })).toEqual([]);
  });

  it("names each missing or mistyped field", () => {
    expect(problems({ name: 1, count: "1", live: false, tags: {} })).toEqual(["name", "count", "tags"]);
    expect(problems({})).toEqual(["name", "count", "live", "tags"]);
  });

  it("lets an optional field be left out but not null", () => {
    expect(problems({ ...good, note: undefined })).toEqual([]);
    expect(problems({ ...good, note: null })).toEqual(["note"]);
  });

  it("rejects a value that is not an object", () => {
    for (const value of [null, undefined, "a", 1, []]) expect(problems(value)).toEqual(["(the payload)"]);
  });
});
