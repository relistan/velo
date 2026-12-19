// The history seam (014, plan §2.2). Components never touch location, history or
// document.title directly; they read and drive this interface, so tests use a
// FakeNavigation and nothing is shared through globals (TESTING §4.1, §4.3,
// §12.2).

/** Navigation is the app's one window onto browser history and the title. */
export interface Navigation {
  /** path returns the current path (including any query and hash). */
  path(): string;
  /** push adds a history entry and notifies subscribers. */
  push(path: string): void;
  /** replace rewrites the current entry and notifies subscribers. */
  replace(path: string): void;
  /** subscribe registers a listener for path changes; returns an unsubscribe. */
  subscribe(fn: (path: string) => void): () => void;
  /** setTitle sets document.title. */
  setTitle(text: string): void;
}

/** browserNavigation is the real seam over the History API and document.title. */
export function browserNavigation(win: Window = window, doc: Document = document): Navigation {
  const listeners = new Set<(path: string) => void>();

  const notify = (): void => {
    const path = win.location.pathname + win.location.search + win.location.hash;
    for (const fn of listeners) {
      fn(path);
    }
  };

  // A user's Back/Forward fires popstate; re-read the location and notify.
  win.addEventListener("popstate", notify);

  return {
    path: () => win.location.pathname + win.location.search + win.location.hash,
    push: (path) => {
      win.history.pushState(null, "", path);
      notify();
    },
    replace: (path) => {
      win.history.replaceState(null, "", path);
      notify();
    },
    subscribe: (fn) => {
      listeners.add(fn);
      return () => listeners.delete(fn);
    },
    setTitle: (text) => {
      doc.title = text;
    },
  };
}
