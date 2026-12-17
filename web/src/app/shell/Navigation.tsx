import type { JSX } from "preact";
import { useEffect, useRef } from "preact/hooks";
import type { FolderSummary } from "../api/types";
import { strings } from "../strings";
import type { ShellStore } from "./store";
import type { RoleView, Route } from "../router/routes";

// The navigation column (014, SPEC §15.2; 033 SPEC §15.9). It lists the role
// views with counts (Inbox unread, Drafts total) and the folder tree nested from
// parentId. Below 1280 px the CSS shrinks it to an icon rail, and below 768 px it
// becomes a drawer over the list: this component renders both shapes from one
// tree, so a keyboard user keeps every destination reachable by accessible name
// and the rail's glyphs never stand alone (each link keeps `aria-label`).
const roleViews: readonly RoleView[] = ["inbox", "starred", "sent", "drafts", "all", "spam", "trash"];

/** monogram is the rail glyph for a view: a stable letter, no icon font (plan §3.4). */
const monograms: Record<RoleView, string> = {
  inbox: "I",
  starred: "S",
  sent: "T",
  drafts: "D",
  all: "A",
  spam: "!",
  trash: "X",
};

export function Navigation({ store }: { readonly store: ShellStore }): JSX.Element {
  const narrow = store.narrow.value;
  const drawerOpen = store.drawerOpen.value;
  const navOpen = store.navOpen.value;
  const expanded = store.nav.value === "expanded";
  const drawerRef = useRef<HTMLElement | null>(null);

  // Below 768 px the drawer is a modal overlay: Esc closes it and returns focus
  // to the menu button that opened it (SPEC §15.9, plan §4). The wide rail is
  // not modal and never traps a keyboard user.
  useEffect(() => {
    if (!narrow || !drawerOpen) {
      return undefined;
    }

    const onKeyDown = (ev: KeyboardEvent): void => {
      if (ev.key === "Escape") {
        store.closeNav();
        requestMenuFocus();
      }
    };

    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [narrow, drawerOpen, store]);

  const classNames = [
    "nav",
    narrow ? "nav--drawer" : "",
    !narrow && expanded ? "nav--expanded" : "",
    !navOpen ? "nav--collapsed" : "",
    narrow && drawerOpen ? "nav--open" : "",
  ]
    .filter((c) => c !== "")
    .join(" ");

  return (
    <>
      {narrow && drawerOpen ? (
        <button
          type="button"
          class="nav__backdrop"
          aria-label={strings.shell.drawerClose}
          onClick={() => {
            store.closeNav();
            requestMenuFocus();
          }}
        />
      ) : null}
      <nav
        ref={drawerRef}
        id="velo-nav"
        class={classNames}
        aria-label={strings.shell.navLabel}
        // A collapsed rail and a closed drawer are not merely off-screen: they
        // are removed from the tab order and the accessibility tree, so a
        // keyboard/screen-reader user never reaches an invisible destination
        // (033 B2). `inert` handles focus; `aria-hidden` handles role queries
        // and assistive tech. An open drawer is not modal (no aria-modal on a
        // non-dialog role); the backdrop and Esc close it (plan §4).
        inert={!navOpen}
        aria-hidden={!navOpen ? true : undefined}
      >
        <button type="button" class="nav__compose" onClick={() => go(store, () => store.openCompose())}>
          <span class="nav__compose-glyph" aria-hidden="true">
            ✎
          </span>
          <span class="nav__compose-label">{strings.compose.title}</span>
        </button>
        <ul class="nav__list">
          {roleViews.map((view) => (
            <li key={view}>
              <NavLink
                label={strings.shell.views[view]}
                glyph={monograms[view]}
                route={{ view, page: 1 }}
                current={store.route.value.view === view}
                count={roleCount(view, store.folders.value?.folders ?? [])}
                countTitle={view === "inbox" ? strings.shell.unreadLabel : undefined}
                onGo={() => go(store, () => void store.showRoute({ view, page: 1 }))}
              />
            </li>
          ))}
        </ul>
        <FolderSection store={store} />
      </nav>
    </>
  );
}

/**
 * go runs a navigation action, then closes an open drawer and returns focus to
 * the menu button (033, SPEC §15.9). Picking a destination unmounts the focused
 * link inside the now inert nav, so without this focus would fall to <body>.
 */
function go(store: ShellStore, action: () => void): void {
  const wasDrawer = store.narrow.value && store.drawerOpen.value;
  action();
  store.closeNav();
  if (wasDrawer) {
    requestMenuFocus();
  }
}

/** requestMenuFocus returns focus to the menu button after the drawer closes. */
function requestMenuFocus(): void {
  const button = document.querySelector<HTMLElement>(".topbar__menu");
  button?.focus();
}

/** FolderSection renders the folder tree when folders exist. */
function FolderSection({ store }: { readonly store: ShellStore }): JSX.Element | null {
  const folders = store.folders.value;
  const tree = buildFolderTree(folders?.folders ?? []);
  if (tree.length === 0) {
    return null;
  }

  const delim = folders?.delim ?? "/";
  const route = store.route.value;

  return (
    <div class="nav__folders">
      <h2 class="nav__heading">{strings.shell.foldersHeading}</h2>
      <FolderTree
        nodes={tree}
        delim={delim}
        current={route}
        store={store}
        onGo={(name) => go(store, () => void store.showRoute({ view: "folder", folderName: name, page: 1 }))}
      />
    </div>
  );
}

/** NavLink is one role-view link with optional count and its rail glyph. */
function NavLink(props: {
  readonly label: string;
  readonly glyph?: string;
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
      title={props.label}
      onClick={(e) => {
        e.preventDefault();
        props.onGo();
      }}
    >
      {props.glyph !== undefined ? (
        <span class="nav__glyph" aria-hidden="true">
          {props.glyph}
        </span>
      ) : null}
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
  readonly store: ShellStore;
  readonly onGo: (name: string) => void;
}): JSX.Element {
  return (
    <ul class="nav__tree">
      {props.nodes.map((node) => (
        <li
          key={node.folder.id}
          class={[
            "nav__folder-node",
            props.store.dropTarget.value === node.folder.name ? "nav__folder-node--drop" : "",
            props.store.dragKeys.value !== null && props.store.canDropOnFolder(node.folder.name)
              ? "nav__folder-node--droppable"
              : "",
          ]
            .filter((c) => c !== "")
            .join(" ")}
          onDragOver={(ev: DragEvent) => {
            // Only a movable folder claims the drop; every other target leaves
            // the browser's default refusal in place and sends no request.
            if (!props.store.canDropOnFolder(node.folder.name)) {
              return;
            }

            ev.preventDefault();
            if (ev.dataTransfer != null) {
              ev.dataTransfer.dropEffect = "move";
            }

            props.store.setDropTarget(node.folder.name);
          }}
          onDragLeave={() => {
            if (props.store.dropTarget.value === node.folder.name) {
              props.store.setDropTarget(null);
            }
          }}
          onDrop={(ev: DragEvent) => {
            ev.preventDefault();
            void props.store.dropOnFolder(node.folder.name);
          }}
        >
          <NavLink
            label={displayFolderName(node.folder, props.delim)}
            route={{ view: "folder", folderName: node.folder.name, page: 1 }}
            current={props.current.view === "folder" && props.current.folderName === node.folder.name}
            count={node.folder.unread}
            countTitle={strings.shell.unreadLabel}
            onGo={() => props.onGo(node.folder.name)}
          />
          {node.children.length > 0 ? (
            <FolderTree
              nodes={node.children}
              delim={props.delim}
              current={props.current}
              store={props.store}
              onGo={props.onGo}
            />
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
