import { formatBytes } from "@loomarr/core/format";
import { Action, Badge, FileName, Surface, Text } from "@loomarr/design-system";
import { type ComponentRef, type RefObject, useEffect, useRef, useState } from "react";
import { View } from "react-native";

import { fileName, pictureClass } from "../file-facts";
import { fileState, isBrokenFile } from "../file-state";
import { Line, Stack } from "../library-poster";
import type { LibraryTitleFile } from "../library-title/library-title.type";
import { useTitleLayout } from "../title-parts";

// A MOVIE'S COPIES (#4476, decisions 24 and 37): one card listing each file by quality, size and
// what it is to the title. Only an extra copy can be removed.

// What takes focus: a button, or a heading's wrapper.
type Focusable = { focus: () => void };

const copyName = (file: LibraryTitleFile) => {
  const quality = file.picture ? pictureClass(file.picture) : undefined;
  const name = quality ? `${quality} copy` : isBrokenFile(file) ? "A copy that can't be played" : "A copy";
  return file.part ? `${name}, part ${file.part}` : name;
};

const removeWords = (file: LibraryTitleFile) => {
  const copy = file.picture
    ? `Remove the ${pictureClass(file.picture)} copy`
    : isBrokenFile(file)
      ? "Remove the broken copy"
      : "Remove the extra copy";
  return file.part ? `${copy} of part ${file.part}` : copy;
};

const baseName = (path: string) => path.split(/[\\/]/).pop() ?? path;

// Where a file's name claims a quality its picture doesn't have.
const falseClaim = (file: LibraryTitleFile) => {
  const match = /(?<![a-z0-9])(2160p|4k|uhd|1080p|720p|576p|480p)(?![a-z0-9])/i.exec(baseName(file.path));
  const stated = match?.[1]?.toLowerCase();
  if (!file.picture || !match || !stated) return undefined;
  const claimed =
    stated === "1080p" || stated === "720p" ? stated : stated === "576p" || stated === "480p" ? "SD" : "4K";
  return claimed === pictureClass(file.picture) ? undefined : match.index;
};

// A file name's words, split on spaces, dots and underscores, and where each sits in the name.
const nameWords = (name: string) =>
  Array.from(name.matchAll(/[^ ._]+/g), (match) => ({
    text: match[0],
    from: match.index,
    to: match.index + match[0].length,
  }));

// For each file, the shortest run of its name that differs from the others: the words every name
// starts and ends with, extension included, are left off. A run takes in the name's false quality
// claim, wherever that sits. Files with one name in different folders are named with their folder.
const nameParts = (files: readonly LibraryTitleFile[]) => {
  const paths = files.map((file) => file.path);
  const names = paths.map(baseName);
  const split = [...new Set(names)].map(nameWords);
  const fewest = Math.min(...split.map((words) => words.length));
  const shared = (at: (words: ReturnType<typeof nameWords>, k: number) => string | undefined) => {
    let count = 0;
    while (count < fewest && split.every((w) => at(w, count) === at(split[0] ?? [], count))) count += 1;
    return count;
  };
  let before = shared((words, k) => words[k]?.text);
  let after = shared((words, k) => words[words.length - 1 - k]?.text);
  // Every name keeps at least one word: "Kites" beside "Kites - Cut" reads from "Kites".
  while (before + after >= fewest && before + after > 0) {
    if (before > 0) before -= 1;
    else after -= 1;
  }
  const parts = files.map((file, i) => {
    const name = names[i] ?? "";
    const words = nameWords(name);
    const claim = falseClaim(file);
    const claimed = claim === undefined ? -1 : words.findIndex((word) => word.to > claim);
    const first = claimed < 0 ? before : Math.min(before, claimed);
    const last = Math.max(words.length - after - 1, claimed);
    return split.length > 1 ? name.slice(words[first]?.from, words[last]?.to) : name;
  });
  return new Map(
    files.map((file, i) => {
      const name = names[i] ?? "";
      if (names.filter((other) => other === name).length > 1) {
        return [file.path, fileName(file.path, paths)];
      }
      // Names that differ only in their separators have no words to set them apart.
      const unclear = parts.some((part, j) => part === parts[i] && names[j] !== name);
      return [file.path, unclear ? name : (parts[i] ?? name)];
    }),
  );
};

// A row whose words don't settle which file it is: the name claims a quality the picture doesn't
// have, or it has no picture to read and there are other rows.
const needsPart = (file: LibraryTitleFile, files: readonly LibraryTitleFile[]) =>
  file.picture ? falseClaim(file) !== undefined : files.length > 1 && isBrokenFile(file);

// Rows that read alike, by quality and size, and rows `needsPart` picks, show the part of their
// file names that differs.
const fileParts = (files: readonly LibraryTitleFile[]) => {
  const alike = new Map<string, LibraryTitleFile[]>();
  for (const file of files) {
    if (!file.picture) continue;
    const reads = `${copyName(file)}|${formatBytes(file.size)}`;
    alike.set(reads, [...(alike.get(reads) ?? []), file]);
  }
  const parts = new Map<string, string>();
  for (const group of alike.values()) {
    if (group.length < 2) continue;
    for (const [path, part] of nameParts(group)) parts.set(path, part);
  }
  const everyPart = nameParts(files);
  for (const file of files) {
    if (!parts.has(file.path) && needsPart(file, files)) {
      parts.set(file.path, everyPart.get(file.path) ?? "");
    }
  }
  return parts;
};

// Each extra's Remove names one file: its words, and the part of its file name the row shows.
// Otherwise its words, then its size where the words repeat, then its place among the copies that
// still match.
const removeNames = (extras: readonly LibraryTitleFile[], parts: ReadonlyMap<string, string>) => {
  const words = extras.map((file) => {
    const part = parts.get(file.path);
    return part ? `${removeWords(file)} ${part}` : removeWords(file);
  });
  const sized = extras.map((file, i) =>
    words.filter((w) => w === words[i]).length > 1 ? `${words[i]}, ${formatBytes(file.size)}` : words[i],
  );
  return new Map(
    extras.map((file, i) => {
      const twins = sized.filter((s) => s === sized[i]).length;
      if (twins < 2) {
        return [file.path, sized[i] === removeWords(file) ? undefined : sized[i]];
      }
      const place = sized.slice(0, i + 1).filter((s) => s === sized[i]).length;
      return [file.path, `${sized[i]}, copy ${place} of ${twins}`];
    }),
  );
};

// FOCUS AFTER A REMOVAL: the pressed button leaves with its row once the page refetches without
// the file. Focus then goes to the next copy's Remove, else the Copies heading, else (the card is
// gone too) the page heading. A removal that fails leaves focus where it is.
type ViewRef = RefObject<ComponentRef<typeof View> | null>;

interface CopyFocus {
  cardHeading: ViewRef;
  pageHeading: ViewRef;
  holdRemove: (path: string) => (node: unknown) => void;
  removing: (path: string) => void;
  failed: (path: string) => void;
}

const useCopyFocus = (files: readonly LibraryTitleFile[]): CopyFocus => {
  const removes = useRef(new Map<string, Focusable>());
  const cardHeading = useRef<ComponentRef<typeof View>>(null);
  const pageHeading = useRef<ComponentRef<typeof View>>(null);
  const pending = useRef<{ path: string; next: string[] } | undefined>(undefined);

  useEffect(() => {
    const out = pending.current;
    if (!out || files.some((file) => file.path === out.path)) return;
    pending.current = undefined;
    const next = out.next.map((path) => removes.current.get(path)).find(Boolean);
    const target =
      next ?? (cardHeading.current as Focusable | null) ?? (pageHeading.current as Focusable | null);
    target?.focus();
  }, [files]);

  return {
    cardHeading,
    pageHeading,
    holdRemove: (path: string) => (node: unknown) => {
      if (node) removes.current.set(path, node as Focusable);
      else removes.current.delete(path);
    },
    removing: (path: string) => {
      const after = files.slice(files.findIndex((file) => file.path === path) + 1);
      pending.current = {
        path,
        next: after.filter((file) => file.state === "extra").map((file) => file.path),
      };
    },
    failed: (path: string) => {
      if (pending.current?.path === path) pending.current = undefined;
    },
  };
};

// The row stays until the page refetches without the file; a press while one is out is dropped.
const Copy = ({
  file,
  accessibilityLabel,
  namePart,
  focus,
  onRemove,
}: {
  file: LibraryTitleFile;
  /** Set when another row's button reads the same. */
  accessibilityLabel?: string;
  /** The part of the file's name that sets it apart, where the row's words don't. */
  namePart?: string;
  focus: CopyFocus;
  onRemove: (path: string) => Promise<void>;
}) => {
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const { density } = useTitleLayout();
  const remove = () => {
    if (busy) return;
    setBusy(true);
    setFailed(false);
    focus.removing(file.path);
    onRemove(file.path).then(
      () => setBusy(false),
      () => {
        focus.failed(file.path);
        setBusy(false);
        setFailed(true);
      },
    );
  };
  const { tone, words } = fileState(file);
  return (
    <Stack gap="inline" role="listitem">
      <Line columnGap="control" rowGap="inline">
        <Line columnGap="control" flexBasis={240} flexGrow={1} minWidth={0}>
          <Text textRole="body">{copyName(file)}</Text>
          <Text textRole="compact" tone="muted">
            {formatBytes(file.size)}
          </Text>
          {/* One line, shortened in the middle, so a long name keeps its end and never widens the row. */}
          {namePart ? (
            <Stack flexShrink={1} minWidth={0}>
              <FileName name={namePart} tone="secondary" />
            </Stack>
          ) : null}
          <Badge tone={tone}>{words}</Badge>
        </Line>
        {file.state === "extra" ? (
          <Action
            accessibilityLabel={accessibilityLabel}
            density={density}
            onPress={remove}
            ref={focus.holdRemove(file.path)}
            variant="outline"
          >
            {removeWords(file)}
          </Action>
        ) : null}
      </Line>
      {failed ? (
        <Text textRole="body" tone="secondary">
          Couldn't remove it. Loomarr may not be allowed to change this folder.
        </Text>
      ) : null}
    </Stack>
  );
};

/** Whether a movie's files need the card: more than one, or one that can't be played. */
const needsCopies = (files: readonly LibraryTitleFile[]) => files.length > 1 || files.some(isBrokenFile);

const Copies = ({
  files,
  focus,
  onRemove,
}: {
  files: readonly LibraryTitleFile[];
  focus: CopyFocus;
  onRemove: (path: string) => Promise<void>;
}) => {
  const extras = files.filter((file) => file.state === "extra");
  const attention = extras.length > 0 || files.some(isBrokenFile);
  const parts = fileParts(files);
  const names = removeNames(extras, parts);
  return (
    <Surface borderColor={attention ? "stateWarning" : undefined} gap="control" padding="section">
      {/* Takes focus from script only, after the last removable copy goes. */}
      <View ref={focus.cardHeading} tabIndex={-1}>
        <Text as="h2" textRole="title">
          Copies
        </Text>
      </View>
      {extras.length > 0 ? (
        <Text textRole="body" tone="secondary">
          Loomarr plays another copy in place of an extra one, so an extra copy never plays. Removing it moves
          it to Loomarr's trash. You can undo right after. After that, the file is in the .loomarr-trash
          folder inside its media folder for 30 days.
        </Text>
      ) : null}
      <Stack gap="control" role="list">
        {files.map((file) => (
          <Copy
            accessibilityLabel={names.get(file.path)}
            file={file}
            focus={focus}
            key={file.path}
            onRemove={onRemove}
            namePart={parts.get(file.path)}
          />
        ))}
      </Stack>
    </Surface>
  );
};

export { Copies, needsCopies, useCopyFocus };
