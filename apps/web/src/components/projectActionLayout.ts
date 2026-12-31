import { scopedProjectKey } from "@t3tools/client-runtime/environment";
import type { ScopedProjectRef } from "@t3tools/contracts/environment";
import type { ProjectScript } from "@t3tools/contracts/project";
import * as Schema from "effect/Schema";

import { useLocalStorage } from "../hooks/useLocalStorage";

const Layout = Schema.Struct({
  enabled: Schema.Boolean,
  rows: Schema.Array(Schema.Array(Schema.String)),
  hidden: Schema.Array(Schema.String),
});
export type ActionLayout = typeof Layout.Type;
const DEFAULT_LAYOUT: ActionLayout = { enabled: true, rows: [], hidden: [] };

export function useProjectActionLayout(project: ScopedProjectRef) {
  return useLocalStorage(
    `t3code:project-action-layout:${scopedProjectKey(project)}`,
    DEFAULT_LAYOUT,
    Layout,
  );
}

// Keep the user's breaks across renames and insert newly available actions at the end.
export function resolveActionLayout(layout: ActionLayout, scripts: readonly ProjectScript[]) {
  const remaining = new Map(scripts.map((script) => [script.id, script]));
  const take = (ids: readonly string[]) =>
    ids.flatMap((id) => {
      const script = remaining.get(id);
      remaining.delete(id);
      return script ? [script] : [];
    });
  const hidden = take(layout.hidden);
  const rows = layout.rows.map(take).filter((row) => row.length > 0);
  if (remaining.size) {
    if (!rows.length) rows.push([]);
    rows[rows.length - 1]!.push(...remaining.values());
  }
  return { rows, hidden };
}

export function moveAction(
  layout: ActionLayout,
  id: string,
  row: number | "hidden",
  index = Infinity,
): ActionLayout {
  const rows = layout.rows.map((items) => items.filter((item) => item !== id));
  const hidden = layout.hidden.filter((item) => item !== id);
  if (row === "hidden") {
    hidden.push(id);
  } else {
    const from = layout.rows[row]?.indexOf(id) ?? -1;
    if (row === rows.length) rows.push([]);
    rows[row]!.splice(from >= 0 && from < index ? index - 1 : index, 0, id);
  }
  return { enabled: layout.enabled, rows: rows.filter((items) => items.length > 0), hidden };
}
