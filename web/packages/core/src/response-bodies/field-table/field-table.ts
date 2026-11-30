// The one check of an object against a table of the `typeof` each field has. Response bodies and
// event frames both build on it. The event stream is part of the web app's first download, which
// has a size budget: this module imports nothing.

type Kind<V> = V extends string
  ? "string"
  : V extends number
    ? "number"
    : V extends boolean
      ? "boolean"
      : V extends unknown[]
        ? "array"
        : never;

// A trailing `?` marks a field the server may leave out (a `null` still fails).
type FieldKind<V> = undefined extends V ? `${Kind<NonNullable<V>>}?` : Kind<NonNullable<V>>;

/** Some of T's fields; only those listed are checked. A name that disagrees with T does not compile. */
type FieldTable<T> = { [K in keyof T]?: FieldKind<T[K]> };

/** Every field of T: a table that omits one does not compile. */
type EveryField<T> = { [K in keyof T]-?: FieldKind<T[K]> };

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value);

/**
 * Builds the check for one table. It returns what is wrong with a value, by field name, and is empty
 * when every listed field has its kind. A value that is not an object is `(the payload)`.
 */
const fieldTable = <T>(fields: FieldTable<T>): ((value: unknown) => string[]) => {
  const checked = (Object.entries(fields) as [string, string][]).map(([name, expected]) => {
    const optional = expected.endsWith("?");
    return { name, optional, kind: optional ? expected.slice(0, -1) : expected };
  });
  return (value) => {
    if (!isObject(value)) return ["(the payload)"];
    const problems: string[] = [];
    for (const { name, optional, kind } of checked) {
      const field = value[name];
      if (optional && field === undefined) continue;
      if (kind === "array" ? !Array.isArray(field) : typeof field !== kind) problems.push(name);
    }
    return problems;
  };
};

export type { EveryField, FieldTable };
export { fieldTable };
