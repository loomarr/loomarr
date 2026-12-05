import * as searchApi from "@loomarr/api/endpoints/search";
import type { ProposalItem } from "@loomarr/api/models/proposalItem";
import { unwrap } from "@loomarr/api/unwrap";
import { provisionKey } from "@loomarr/core/provision";
import { movieCollectionKeys } from "@/components/loomarr/ai/movie-collection-choices";
import type { ProposalEditProps } from "../proposal-edit.type";

type Options = {
  // The titles the reviewer can see, current picks first.
  visible: ProposalItem[];
  editable: boolean;
  // Whether the caller supplies the collections, which turns the lookup off.
  injected: boolean;
  collections: NonNullable<ProposalEditProps["movieCollections"]>;
  loading: boolean;
  incomplete: boolean;
};

// The visible review is the lookup boundary: collection suggestions must be grounded in a movie
// the reviewer can already see, never in an unrelated model guess. Current picks take precedence
// over optional suggestions when the API's bounded request is full.
const useMovieCollections = ({ visible, editable, injected, collections, loading, incomplete }: Options) => {
  const collectionKeys = movieCollectionKeys(visible);
  const seenCollectionKeys = new Set(collectionKeys);
  const resolution = searchApi.useResolveMovieCollections(
    { key: collectionKeys },
    {
      query: {
        enabled: editable && !injected && collectionKeys.length > 0,
        retry: false,
        placeholderData: (previous) => previous,
      },
    },
  );
  const resolved = (unwrap(resolution.data, (body) => body)?.collections ?? []).filter((collection) =>
    collection.members.some((member) => seenCollectionKeys.has(provisionKey(member))),
  );

  return {
    collections: injected ? collections : resolved,
    loading: loading || (!injected && resolution.isFetching && resolution.data === undefined),
    incomplete: incomplete || (!injected && unwrap(resolution.data, (body) => body)?.complete === false),
  };
};

export { useMovieCollections };
