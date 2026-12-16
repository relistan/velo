import type { JSX } from "preact";
import type { FolderSummary } from "../api/types";
import { strings } from "../strings";
import type { ShellStore } from "./store";
import type { RoleView, Route } from "../router/routes";

// The navigation column (014, SPEC §15.2, plan §1). In 014 it lists the role
// views with counts (Inbox unread, Drafts total) and the folder tree nested from
// parentId. Compose, the `+` create button, drag-and-drop and the icon rail are
// later items (026, 034, 033); none is shown yet.
const roleViews: readonly RoleView[] = ["inbox", "starred", "sent", "drafts", "all", "spam", "trash"];

export function Navigation({ store }: { readonly store: ShellStore }): JSX.Element {
  if (store.navCollapsed.value) {
    // Collapsed: an empty rail; 033 turns this into the icon rail/drawer.
    return <nav id="velo-nav" class="nav nav--collapsed" aria-label={strings.shell.navLabel} />;
  }

  const folders = store.folders.value;
  const route = store.route.value;
  const tree = buildFolderTree(folders?.folders ?? []);
  const delim = folders?.delim ?? "/";

  return (
    <nav id="velo-nav" class="nav" aria-label={strings.shell.navLabel}>
      <button type="button" class="nav__compose" onClick={() => store.openCompose()}>
        {strings.compose.title}
      </button>
      <ul class="nav__list">
        {roleViews.map((view) => (
          <li key={view}>
            <NavLink
              label={strings.shell.views[view]}
              route={{ view, page: 1 }}
              current={route.view === view}
              count={roleCount(view, folders?.folders ?? [])}
              countTitle={view === "inbox" ? strings.shell.unreadLabel : undefined}
              onGo={() => void store.showRoute({ view, page: 1 })}
            />
          </li>
        ))}
      </ul>

      {tree.length > 0 ? (
        <div class="nav__folders">
          <h2 class="nav__heading">{strings.shell.foldersHeading}</h2>
          <FolderTree
            nodes={tree}
            delim={delim}
            current={route}
            onGo={(name) => void store.showRoute({ view: "folder", folderName: name, page: 1 })}
          />
        </div>
      ) : null}
    </nav>
  );
}

/** NavLink is one role-view link with an optional count. */
function NavLink(props: {
  readonly label: string;
  readonly route: Route;
  readonly current: boolean;
  readonly count: number;
  readonly countTitle?: string;
  readonly onGo: () => void;
}): JSX.Element {
  return (
    <a
      class={props.current ? "nav__link nav__link--current" : "nav__link"}
      href={routeHref(props.route)}
      aria-current={props.current ? "page" : undefined}
      onClick={(e) => {
        e.preventDefault();
        props.onGo();
      }}
    >
      <span class="nav__label">{props.label}</span>
      {props.count > 0 ? (
        <span class="nav__count" title={props.countTitle}>
          {props.count}
        </span>
      ) : null}
    </a>
  );
}

/** A folder tree node with its children. */
interface FolderNode {
  readonly folder: FolderSummary;
  readonly children: FolderNode[];
}

/** FolderTree renders the nested folders from parentId. */
function FolderTree(props: {
  readonly nodes: FolderNode[];
  readonly delim: string;
  readonly current: Route;
  readonly onGo: (name: string) => void;
}): JSX.Element {
  return (
    <ul class="nav__tree">
      {props.nodes.map((node) => (
        <li key={node.folder.id}>
          <NavLink
            label={displayFolderName(node.folder, props.delim)}
            route={{ view: "folder", folderName: node.folder.name, page: 1 }}
            current={props.current.view === "folder" && props.current.folderName === node.folder.name}
            count={node.folder.unread}
            countTitle={strings.shell.unreadLabel}
            onGo={() => props.onGo(node.folder.name)}
          />
          {node.children.length > 0 ? (
            <FolderTree nodes={node.children} delim={props.delim} current={props.current} onGo={props.onGo} />
          ) : null}
        </li>
      ))}
    </ul>
  );
}

/** displayFolderName shows the leaf segment of a full IMAP folder name. */
export function displayFolderName(folder: FolderSummary, delim: string): string {
  if (delim === "") {
    return folder.name;
  }

  const parts = folder.name.split(delim);
  return parts[parts.length - 1] ?? folder.name;
}

/** buildFolderTree turns a flat, id-ordered list into a parentId tree. */
export function buildFolderTree(folders: readonly FolderSummary[]): FolderNode[] {
  const byId = new Map<number, FolderNode>();
  for (const folder of folders) {
    byId.set(folder.id, { folder, children: [] });
  }

  const roots: FolderNode[] = [];
  for (const folder of folders) {
    const node = byId.get(folder.id);
    if (node === undefined) {
      continue;
    }

    const parent = folder.parentId === null ? undefined : byId.get(folder.parentId);
    if (parent === undefined) {
      roots.push(node);
    } else {
      parent.children.push(node);
    }
  }

  return roots;
}

/** roleCount returns the count Gmail shows for a role view. */
function roleCount(view: RoleView, folders: readonly FolderSummary[]): number {
  switch (view) {
    case "inbox":
      return folders.filter((f) => f.role === "inbox").reduce((sum, f) => sum + f.unread, 0);
    case "drafts":
      return folders.filter((f) => f.role === "drafts").reduce((sum, f) => sum + f.total, 0);
    default:
      return 0;
  }
}

/** routeHref builds a real href so the link is keyboard/AT friendly. */
function routeHref(route: Route): string {
  const base = route.view === "folder" ? `folder/${encodeURIComponent(route.folderName ?? "")}` : route.view;
  return `/${base}${route.page > 1 ? `/p${route.page}` : ""}`;
}
