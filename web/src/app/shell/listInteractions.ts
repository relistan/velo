// Pure drag-and-drop helpers for the list (034, SPEC §15.2/§15.3). A drop is
// accepted only by a real folder that can receive mail: never Trash, never
// Drafts, never the folder already being viewed, and never when every dragged
// row is already there. Keeping this pure makes every refusal provable without
// rendering a single row.

import type { FoldersResponse, MessageSummary, ThreadSummary } from "../api/types";
import { rowKey } from "../keyboard/selection";
import type { Route } from "../router/routes";

export type ListItem = ThreadSummary | MessageSummary;

/** movableFolder resolves a drop target name to a folder that accepts moves. */
export function movableFolder(
  folders: FoldersResponse | null,
  name: string,
): FoldersResponse["folders"][number] | undefined {
  return folders?.folders.find(
    (folder) => folder.name === name && folder.role !== "trash" && folder.role !== "drafts",
  );
}

/** alreadyIn reports whether a row is already filed in the named folder. */
export function alreadyIn(item: ListItem, name: string): boolean {
  return "participants" in item
    ? item.folders.some((folder) => folder.name === name)
    : item.folder.name === name;
}

/** canDrop reports whether the named folder accepts the current drag payload. */
export function canDrop(
  route: Route,
  folders: FoldersResponse | null,
  items: readonly ListItem[],
  keys: ReadonlySet<string>,
  name: string,
): boolean {
  if (keys.size === 0 || movableFolder(folders, name) === undefined) {
    return false;
  }

  if (route.view === "folder" && route.folderName === name) {
    return false;
  }

  const dragged = items.filter((item) => keys.has(rowKey(item)));
  if (dragged.length === 0) {
    return false;
  }

  return !dragged.every((item) => alreadyIn(item, name));
}
