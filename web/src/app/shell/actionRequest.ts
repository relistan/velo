// The shared route→action-request helper (032, plan §2). Both the conversation
// toolbar and the keyboard's act-on-current path build the same request shape:
// the current view, the current folder id when the view is a folder, and the
// threads to act on. Keeping it here means a shortcut sends exactly what the
// equivalent button sends (plan §4).

import type { ActionRequest, FoldersResponse, ViewKind } from "../api/types";
import type { Route } from "../router/routes";

/** baseRequest builds the common part of an action request for the route. */
export function baseRequest(
  route: Route,
  folders: FoldersResponse | null,
  threads: readonly string[],
): Pick<ActionRequest, "threads" | "view" | "folder"> {
  const base: Pick<ActionRequest, "threads" | "view" | "folder"> = {
    threads,
    view: route.view as ViewKind,
  };

  if (route.view === "folder") {
    const folder = folders?.folders.find((f) => f.name === route.folderName);
    if (folder !== undefined) {
      return { ...base, folder: folder.id };
    }
  }

  return base;
}
