// The read-state event seam (velo-2dn). The code path that issues a mark-read
// or mark-unread action publishes one read-state-updated event here; the list
// store subscribes and applies it to the visible rows, cached pages, folder
// unread counts and title. The reader never patches the list directly.
//
// The bus is created per store instance (TESTING.md §4.1, §12.2), so two stores
// never share listeners or state. Events are synchronous, matching the rest of
// the shell's optimistic updates.

/** ReadStateUpdate names the rows whose unread flag changed and its new value. */
export interface ReadStateUpdate {
  /** Affected conversation keys (or message rows' thread keys). */
  readonly threads: readonly string[];
  /** Affected message row ids (conversation view off). */
  readonly messages?: readonly number[];
  /** The new unread flag those rows should carry. */
  readonly unread: boolean;
}

/**
 * ReadStateEffect is the undo handle for one applied update. revert restores
 * exactly the rows, cached conversations and folder counts that update changed,
 * leaving anything modified by a later update alone (velo-2dn review).
 */
export interface ReadStateEffect {
  /** revert undoes the update and reports whether anything was restored. */
  revert(): boolean;
}

/** ReadStateListener applies one update and returns its undo handle, if any. */
export type ReadStateListener = (update: ReadStateUpdate) => ReadStateEffect | null;

/** ReadStateEvents is the per-store read-state event bus. */
export interface ReadStateEvents {
  /**
   * emit delivers the event to every subscriber and returns a combined undo
   * handle, or null when no subscriber changed anything. revert runs each
   * subscriber's undo in reverse order.
   */
  emit(update: ReadStateUpdate): ReadStateEffect | null;
  /** subscribe registers a listener and returns its unsubscribe function. */
  subscribe(listener: ReadStateListener): () => void;
}

/** createReadStateEvents builds a per-store read-state event bus. */
export function createReadStateEvents(): ReadStateEvents {
  const listeners = new Set<ReadStateListener>();

  return {
    emit(update) {
      const effects: ReadStateEffect[] = [];
      for (const listener of [...listeners]) {
        if (!listeners.has(listener)) {
          continue;
        }

        const effect = listener(update);
        if (effect !== null) {
          effects.push(effect);
        }
      }

      if (effects.length === 0) {
        return null;
      }

      return {
        revert() {
          let changed = false;
          for (const effect of effects.reverse()) {
            if (effect.revert()) {
              changed = true;
            }
          }

          return changed;
        },
      };
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}
