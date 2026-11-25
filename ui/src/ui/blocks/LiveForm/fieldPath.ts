// cryo (local change to LiveForm, see DESIGN.md): the server names a refused nested field by its
// path ("psql.stagingVolume"), while the form tracks top-level fields ("psql"). These resolve a
// path against the form's values, so a nested refusal shows at its Field only and clears like any.

/** The top-level field a refused path belongs to: "psql" for "psql.stagingVolume". */
export function fieldRoot(path: string): string {
  return path.split('.')[0] ?? path
}

/** The value at a dotted path, undefined where the path leaves the record. */
export function fieldValue(record: Record<string, unknown>, path: string): unknown {
  return path.split('.').reduce<unknown>((value, key) => (value !== null && typeof value === 'object' ? (value as Record<string, unknown>)[key] : undefined), record)
}
