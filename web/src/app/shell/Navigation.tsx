import type { JSX } from "preact";
import { Icon, type IconName } from "../../design/IconSprite";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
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

/** viewIcons is the glyph for each role view, shown beside its label and alone on the rail. */
const viewIcons: Record<RoleView, IconName> = {
  inbox: "inbox",
  starred: "starOutline",
  sent: "send",
  drafts: "draft",
  all: "allMail",
  spam: "spam",
  trash: "delete",
};

export function Navigation({ store }: { readonly store: ShellStore }): JSX.Element {
  const narrow = store.narrow.value;
  const drawerOpen = store.drawerOpen.value;
  const navOpen = store.navOpen.value;
  const expanded = store.nav.value === "expanded";
  const drawerRef = useRef<HTMLElement | null>(null);
  const [folderActionsOpen, setFolderActionsOpen] = useState(false);
  const [folderDialog, setFolderDialog] = useState<FolderDialog | null>(null);

  // Below 768 px the drawer is a modal overlay: Esc closes it and returns focus
  // to the menu button that opened it (SPEC §15.9, plan §4). The wide rail is
  // not modal and never traps a keyboard user.
  useLayoutEffect(() => {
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
            <Icon name="edit" />
          </span>
          <span class="nav__compose-label">{strings.compose.title}</span>
        </button>
        <ul class="nav__list">
          {roleViews.map((view) => (
            <li key={view}>
              <NavLink
                label={strings.shell.views[view]}
                glyph={viewIcons[view]}
                route={{ view, page: 1 }}
                current={store.route.value.view === view}
                count={roleCount(view, store.folders.value?.folders ?? [])}
                countTitle={view === "inbox" ? strings.shell.unreadLabel : undefined}
                unreadPill={view === "inbox"}
                onGo={() => go(store, () => void store.showRoute({ view, page: 1 }))}
              />
            </li>
          ))}
        </ul>
        <FolderSection store={store} />
        <FolderManagement
          store={store}
          open={folderActionsOpen}
          setOpen={setFolderActionsOpen}
          dialog={folderDialog}
          setDialog={setFolderDialog}
        />
      </nav>
    </>
  );
}

/** FolderDialog is the in-progress create/rename/delete form (037, SPEC §8.2). */
type FolderDialog =
  | { readonly kind: "create"; readonly name: string }
  | { readonly kind: "rename"; readonly id: number; readonly current: string; readonly name: string }
  | { readonly kind: "delete"; readonly id: number; readonly current: string };

/**
 * FolderManagement is the navigation's folder affordance (037, SPEC §8.2,
 * §19): create, rename the current folder, and delete it with a confirmation.
 * It only calls the injected API through the store, so the container rules and
 * the accessible names are the same in tests and production.
 */
function FolderManagement(props: {
  readonly store: ShellStore;
  readonly open: boolean;
  readonly setOpen: (open: boolean) => void;
  readonly dialog: FolderDialog | null;
  readonly setDialog: (dialog: FolderDialog | null) => void;
}): JSX.Element {
  const route = props.store.route.value;
  const currentFolder = route.view === "folder"
    ? props.store.folders.value?.folders.find((f) => f.name === route.folderName)
    : undefined;

  return (
    <div class="nav__folder-actions">
      <button
        type="button"
        class="nav__action-toggle"
        aria-haspopup="menu"
        aria-expanded={props.open}
        onClick={() => props.setOpen(!props.open)}
      >
        <span aria-hidden="true">⋯</span>
        <span class="nav__action-label">{strings.shell.foldersActions}</span>
      </button>
      {props.open ? (
        <ul class="nav__action-menu" role="menu" aria-label={strings.shell.foldersActions}>
          <li role="none">
            <button
              type="button"
              role="menuitem"
              class="nav__action-item"
              onClick={() => {
                props.setOpen(false);
                props.setDialog({ kind: "create", name: "" });
              }}
            >
              {strings.shell.newFolder}
            </button>
          </li>
          {currentFolder !== undefined ? (
            <>
              <li role="none">
                <button
                  type="button"
                  role="menuitem"
                  class="nav__action-item"
                  onClick={() => {
                    props.setOpen(false);
                    props.setDialog({ kind: "rename", id: currentFolder.id, current: currentFolder.name, name: currentFolder.name });
                  }}
                >
                  {strings.shell.renameFolder}
                </button>
              </li>
              <li role="none">
                <button
                  type="button"
                  role="menuitem"
                  class="nav__action-item"
                  onClick={() => {
                    props.setOpen(false);
                    props.setDialog({ kind: "delete", id: currentFolder.id, current: currentFolder.name });
                  }}
                >
                  {strings.shell.deleteFolder}
                </button>
              </li>
            </>
          ) : null}
        </ul>
      ) : null}
      {props.dialog !== null ? <FolderDialogForm store={props.store} dialog={props.dialog} onClose={() => props.setDialog(null)} /> : null}
    </div>
  );
}

/** FolderDialogForm renders the create/rename prompt and the delete confirmation. */
function FolderDialogForm(props: {
  readonly store: ShellStore;
  readonly dialog: FolderDialog;
  readonly onClose: () => void;
}): JSX.Element {
  const { dialog, store, onClose } = props;
  const [name, setName] = useState(dialog.kind === "create" || dialog.kind === "rename" ? dialog.name : "");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async (): Promise<void> => {
    setBusy(true);
    setError(null);

    let ok: boolean;
    if (dialog.kind === "create") {
      ok = await store.createFolder(name);
    } else if (dialog.kind === "rename") {
      ok = await store.renameFolder(dialog.id, name);
    } else {
      ok = await store.deleteFolder(dialog.id, dialog.current);
    }

    setBusy(false);
    if (ok) {
      onClose();
    } else if (dialog.kind !== "delete") {
      setError(strings.shell.folderActionFailed);
    }
  };

  return (
    <div class="nav__folder-dialog" role="dialog" aria-modal="true" aria-label={strings.shell.foldersActions}>
      {dialog.kind === "delete" ? (
        <>
          <p>{strings.shell.deleteFolderPrompt}</p>
          <div class="nav__folder-dialog-actions">
            <button type="button" class="nav__action-item" onClick={() => void submit()} disabled={busy}>
              {strings.shell.deleteFolder}
            </button>
            <button type="button" class="nav__action-item" onClick={onClose} disabled={busy}>
              {strings.shell.cancelDialog}
            </button>
          </div>
        </>
      ) : (
        <form
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <label class="nav__folder-dialog-field">
            <span>{dialog.kind === "create" ? strings.shell.newFolderPrompt : strings.shell.renameFolderPrompt}</span>
            <input
              class="nav__folder-dialog-input"
              type="text"
              value={name}
              onInput={(e) => setName((e.currentTarget as HTMLInputElement).value)}
              autoFocus
            />
          </label>
          {error !== null ? <p role="alert">{error}</p> : null}
          <div class="nav__folder-dialog-actions">
            <button type="submit" class="nav__action-item" disabled={busy}>
              {dialog.kind === "create" ? strings.shell.newFolder : strings.shell.renameFolder}
            </button>
            <button type="button" class="nav__action-item" onClick={onClose} disabled={busy}>
              {strings.shell.cancelDialog}
            </button>
          </div>
        </form>
      )}
    </div>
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
  // A route into the folder tree always exposes its path, even when the person
  // has collapsed the section or an ancestor (051, SPEC §15.2).
  const routeFolder = route.view === "folder" ? route.folderName : undefined;
  const path = routeFolderPath(tree, routeFolder);
  const open = store.folderSectionOpen.value || path.found;
  const forcedOpen = path.ancestors;

  return (
    <div class="nav__folders">
      <h2 class="nav__heading">
        <button
          type="button"
          class="nav__folders-toggle"
          aria-expanded={open}
          aria-controls="velo-folders"
          onClick={() => store.toggleFolderSection()}
        >
          <Icon name="caret" size={18} />
          <span class="nav__label">{strings.shell.foldersHeading}</span>
        </button>
      </h2>
      <div id="velo-folders" hidden={!open}>
        <FolderTree
          nodes={tree}
          delim={delim}
          current={route}
          store={store}
          forcedOpen={forcedOpen}
          onGo={(name) => go(store, () => void store.showRoute({ view: "folder", folderName: name, page: 1 }))}
        />
      </div>
    </div>
  );
}

/**
 * routeFolderPath reports whether the route's folder is in the tree and, when
 * it is, the ids of every folder that contains it.
 */
function routeFolderPath(
  tree: readonly FolderNode[],
  target: string | undefined,
): { readonly found: boolean; readonly ancestors: ReadonlySet<number> } {
  const ancestors = new Set<number>();
  if (target === undefined) {
    return { found: false, ancestors };
  }

  const walk = (nodes: readonly FolderNode[]): boolean => {
    for (const node of nodes) {
      if (node.folder.name === target) {
        return true;
      }

      if (walk(node.children)) {
        ancestors.add(node.folder.id);
        return true;
      }
    }

    return false;
  };

  return { found: walk(tree), ancestors };
}

/** NavLink is one role-view link with optional count and its rail glyph. */
function NavLink(props: {
  readonly label: string;
  readonly glyph?: IconName;
  readonly route: Route;
  readonly current: boolean;
  readonly count: number;
  readonly countTitle?: string;
  readonly unreadPill?: boolean;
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
          <Icon name={props.glyph} />
        </span>
      ) : null}
      <span class="nav__label">{props.label}</span>
      {props.count > 0 ? (
        <span class={props.unreadPill ? "nav__count nav__count--unread" : "nav__count"} title={props.countTitle}>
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
  readonly forcedOpen: ReadonlySet<number>;
  readonly onGo: (name: string) => void;
}): JSX.Element {
  return (
    <ul class="nav__tree">
      {props.nodes.map((node) => {
        const hasChildren = node.children.length > 0;
        const manuallyOpen = props.store.expandedFolders.value.has(node.folder.id);
        const forced = hasChildren && props.forcedOpen.has(node.folder.id);
        const open = manuallyOpen || forced;
        const name = displayFolderName(node.folder, props.delim);
        const toggleLabel = (open ? strings.shell.collapseFolder : strings.shell.expandFolder).replace("{folder}", name);
        return (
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
            <div class="nav__folder-row">
              {hasChildren ? (
                <button
                  type="button"
                  class="nav__folder-toggle"
                  aria-expanded={open}
                  aria-controls={`velo-folder-${node.folder.id}`}
                  aria-label={toggleLabel}
                  onClick={() => props.store.toggleFolder(node.folder.id)}
                >
                  <Icon name="caret" size={16} />
                </button>
              ) : (
                <span class="nav__folder-toggle-spacer" aria-hidden="true" />
              )}
              <NavLink
                label={name}
                glyph="folder"
                route={{ view: "folder", folderName: node.folder.name, page: 1 }}
                current={props.current.view === "folder" && props.current.folderName === node.folder.name}
                count={node.folder.unread}
                countTitle={strings.shell.unreadLabel}
                onGo={() => props.onGo(node.folder.name)}
              />
            </div>
            {hasChildren ? (
              <div id={`velo-folder-${node.folder.id}`} hidden={!open}>
                <FolderTree
                  nodes={node.children}
                  delim={props.delim}
                  current={props.current}
                  store={props.store}
                  forcedOpen={props.forcedOpen}
                  onGo={props.onGo}
                />
              </div>
            ) : null}
          </li>
        );
      })}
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
