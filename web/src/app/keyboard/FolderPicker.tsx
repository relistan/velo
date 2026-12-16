import type { JSX } from "preact";
import { useEffect, useRef } from "preact/hooks";
import type { FolderSummary } from "../api/types";
import { strings } from "../strings";
import type { ShellStore } from "../shell/store";
import { displayFolderName } from "../shell/Navigation";

// The go-to / move-to folder picker (032, SPEC §15.6, plan §3.5). `v`/`l` open
// it in move mode (move the open conversation to a folder) and `g l` opens it in
// go mode (navigate to a folder). One keyboard-driven list, so both paths land on
// the same control; `l` and `v` are identical because a message has one folder
// (intent: folders, not labels).
export interface FolderPickerProps {
  readonly store: ShellStore;
  readonly onClose: () => void;
}

export function FolderPicker({ store, onClose }: FolderPickerProps): JSX.Element {
  const folders = store.folders.value;
  const delim = folders?.delim ?? "/";
  const list = folders?.folders ?? [];
  const firstRef = useRef<HTMLButtonElement | null>(null);

  // Focus the first folder on open; restore the previous focus on close, so
  // Esc never strands focus on <body> (SPEC §15.8, plan §4).
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    firstRef.current?.focus();
    return () => previous?.focus?.();
  }, []);

  const choose = (folder: FolderSummary): void => {
    if (store.pickerMode.value === "move") {
      void store.actOnCurrentOrSelection("move", folder.name);
    } else {
      void store.showRoute({ view: "folder", folderName: folder.name, page: 1 });
    }

    onClose();
  };

  return (
    <div class="dialog-backdrop">
      <div class="dialog" role="dialog" aria-modal="true" aria-label={strings.keyboard.folderPickerTitle}>
        <header class="dialog__header">
          <h2 class="dialog__title">{strings.keyboard.folderPickerTitle}</h2>
          <button
            type="button"
            class="dialog__close"
            aria-label={strings.keyboard.folderPickerClose}
            onClick={onClose}
          >
            <span aria-hidden="true">×</span>
          </button>
        </header>
        {list.length === 0 ? (
          <p class="dialog__empty">{strings.shell.empty}</p>
        ) : (
          <ul class="folder-picker">
            {list.map((folder, index) => (
              <li key={folder.id}>
                <button
                  ref={index === 0 ? firstRef : undefined}
                  type="button"
                  class="folder-picker__item"
                  onClick={() => choose(folder)}
                >
                  {displayFolderName(folder, delim)}
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}
