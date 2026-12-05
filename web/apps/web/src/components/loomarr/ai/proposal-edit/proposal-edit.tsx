import type { SearchCandidate } from "@loomarr/api/models/searchCandidate";
import { provisionKey } from "@loomarr/core/provision";
import { Action, Field, Stack, Text } from "@loomarr/design-system";
import { MovieCollectionChoices } from "@/components/loomarr/ai/movie-collection-choices";
import { MoreSuggestions } from "./more-suggestions";
import { buildPicks, type Keyed, proposalItemFromCandidate, withCollectionMembers } from "./pick-model";
import { PickRow } from "./pick-row";
import type { ProposalEditProps } from "./proposal-edit.type";
import { TitleAdder } from "./title-adder";
import { useApprovalEdit } from "./use-approval-edit";
import { useMovieCollections } from "./use-movie-collections";

// The one pre-approval title composer used by both the first-channel review and Queue. Its
// state is only an ApprovalEdit delta; nothing persists until the existing approval gate runs.
const ProposalEdit = (props: ProposalEditProps) => {
  const {
    lineup,
    acquisitions,
    alternates = [],
    optionalSuggestions = [],
    movieCollections = [],
    movieCollectionsLoading = false,
    movieCollectionsIncomplete = false,
    onFindMore,
    findingMore = false,
    episodeSelectionPreview,
    value,
    onChange,
    renderFeedback,
    showNote = false,
    disabled,
  } = props;
  const editable = onChange !== undefined;
  const { dropped, added, note, emit, reset } = useApprovalEdit({
    controlled: Object.hasOwn(props, "value"),
    value,
    onChange,
  });
  const { picks, suggestions, suggestionKeys } = buildPicks({
    lineup,
    acquisitions,
    alternates,
    optionalSuggestions,
    dropped,
    added,
  });
  const collections = useMovieCollections({
    visible: [...lineup, ...acquisitions, ...added, ...optionalSuggestions, ...alternates],
    editable,
    injected: Object.hasOwn(props, "movieCollections"),
    collections: movieCollections,
    loading: movieCollectionsLoading,
    incomplete: movieCollectionsIncomplete,
  });

  const toggleDrop = (key: string) => {
    const next = dropped.includes(key) ? dropped.filter((value) => value !== key) : [...dropped, key];
    emit(next, added, note);
  };

  const addCandidate = (candidate: SearchCandidate) => {
    emit(dropped, [...added, proposalItemFromCandidate(candidate)], note);
  };

  const removeAdded = (key: string) => {
    const next = added.filter((item) => provisionKey(item) !== key);
    emit(dropped, next, note);
  };

  const addSuggestion = (pick: Keyed) => {
    const nextDropped = dropped.includes(pick.key) ? dropped : [...dropped, pick.key];
    emit(nextDropped, [...added, pick.item], note);
  };

  const existingKeys = new Set([
    ...picks.map((pick) => pick.key),
    ...suggestions.map((pick) => pick.key),
    ...added.map(provisionKey),
  ]);
  const baseKeys = new Set(picks.map((pick) => pick.key));
  const selectedKeys = new Set([
    ...picks.filter((pick) => !dropped.includes(pick.key)).map((pick) => pick.key),
    ...added.map(provisionKey),
  ]);

  const addCollectionMembers = (members: SearchCandidate[]) => {
    const next = withCollectionMembers({ members, baseKeys, suggestionKeys, dropped, added });
    emit(next.dropped, next.added, note);
  };
  const edited = dropped.length > 0 || added.length > 0 || note.trim() !== "";

  return (
    <Stack gap="control">
      <Stack align="center" direction="row" gap="inline" justify="between" wrap>
        <div>
          <Text as="h3" textRole="heading">
            Titles
          </Text>
        </div>
        {edited && editable && (
          <Action disabled={disabled} onPress={reset} variant="ghost">
            Reset changes
          </Action>
        )}
      </Stack>

      <Stack
        aria-label="Titles"
        borderColor="$borderDecorative"
        borderRadius={6}
        borderWidth={1}
        paddingHorizontal={12}
        render="ul"
      >
        {picks.map((pick, index) => (
          <PickRow
            key={pick.key || `unkeyed-${pick.item.name}`}
            last={index === picks.length + added.length - 1}
            pick={pick}
            included={!dropped.includes(pick.key)}
            editable={editable}
            disabled={disabled}
            episodeSelectionPreview={episodeSelectionPreview}
            feedback={renderFeedback?.(pick.item)}
            onToggle={() => toggleDrop(pick.key)}
          />
        ))}
        {added.map((item, index) => {
          const key = provisionKey(item);
          return (
            <PickRow
              key={key}
              last={index === added.length - 1}
              pick={{ item, key, kind: item.inLibrary ? "ready" : "missing" }}
              included
              editable={editable}
              disabled={disabled}
              episodeSelectionPreview={episodeSelectionPreview}
              feedback={renderFeedback?.(item)}
              onToggle={() => removeAdded(key)}
            />
          );
        })}
      </Stack>

      <MovieCollectionChoices
        collections={collections.collections}
        selectedKeys={selectedKeys}
        editable={editable}
        disabled={disabled}
        loading={collections.loading}
        incomplete={collections.incomplete}
        onAddCollection={(collection) => addCollectionMembers(collection.members)}
        onAddMember={(member) => addCollectionMembers([member])}
      />

      <TitleAdder editable={editable} disabled={disabled} existingKeys={existingKeys} onAdd={addCandidate} />

      {suggestions.length === 0 && onFindMore && (
        <Action
          disabled={disabled || findingMore}
          icon={findingMore ? "loading" : undefined}
          onPress={onFindMore}
          alignSelf="flex-start"
          variant="outline"
        >
          {findingMore ? "Finding more suggestions…" : "Find more suggestions"}
        </Action>
      )}

      {suggestions.length > 0 && (
        <MoreSuggestions
          suggestions={suggestions}
          editable={editable}
          disabled={disabled}
          findingMore={findingMore}
          episodeSelectionPreview={episodeSelectionPreview}
          renderFeedback={renderFeedback}
          onAdd={addSuggestion}
          onFindMore={onFindMore}
        />
      )}

      {showNote && editable && (
        <Field
          disabled={disabled}
          id="approval-note"
          label="Note to the requester"
          onChangeText={(text) => emit(dropped, added, text)}
          placeholder={edited ? "Explain what you changed" : "Optional"}
          value={note}
        />
      )}
    </Stack>
  );
};

export { ProposalEdit };
