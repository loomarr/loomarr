import * as searchApi from "@loomarr/api/endpoints/search";
import { unwrap } from "@loomarr/api/unwrap";
import { provisionKey } from "@loomarr/core/provision";
import { Action, Stack } from "@loomarr/design-system";
import { useState } from "react";
import { SearchCommand } from "../../../shell";
import type { TitleAdderProps } from "./title-adder.type";

// "Add title" and the search it opens. It stays mounted while it shows nothing, so an open
// search is still open if the editor becomes editable again.
const TitleAdder = ({ editable, disabled, existingKeys, onAdd }: TitleAdderProps) => {
  const [adding, setAdding] = useState(false);
  const [query, setQuery] = useState("");
  const search = searchApi.useSearch(
    { q: query, scope: "all", limit: 8 },
    { query: { enabled: adding && query.trim().length > 1 } },
  );
  const candidates = unwrap(search.data, (body) => body.candidates) ?? [];

  const close = () => {
    setQuery("");
    setAdding(false);
  };

  if (!editable) return null;

  return adding ? (
    <Stack gap="inline">
      <SearchCommand
        query={query}
        onQueryChange={setQuery}
        loading={search.isFetching}
        placeholder="Search for a movie or show…"
        onEscape={close}
        results={candidates
          .filter((candidate) => {
            const key = provisionKey(candidate);
            return key !== "" && !existingKeys.has(key);
          })
          .map((candidate) => ({
            id: provisionKey(candidate),
            scope: candidate.inLibrary ? ("library" as const) : ("tmdb" as const),
            name: candidate.name,
            ...(candidate.year ? { meta: String(candidate.year) } : {}),
            inLibrary: candidate.inLibrary,
          }))}
        onSelect={(result) => {
          const candidate = candidates.find((value) => provisionKey(value) === result.id);
          if (!candidate) return;
          onAdd(candidate);
          close();
        }}
      />
      <Action onPress={close} alignSelf="flex-start" variant="ghost">
        Cancel
      </Action>
    </Stack>
  ) : (
    <Action
      disabled={disabled}
      icon="plus"
      onPress={() => setAdding(true)}
      alignSelf="flex-start"
      variant="outline"
    >
      Add title
    </Action>
  );
};

export { TitleAdder };
