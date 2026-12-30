import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";
import type { ApiClient, ApiError, CacheStatus } from "../api/types";
import { formatCount, formatFullDate } from "../format";
import { attachmentSize } from "../message/attachments";
import { strings } from "../strings";
import type { ShellStore } from "../shell/store";
import "./status.css";

export interface CacheStatusScreenProps {
  readonly store: ShellStore;
  readonly api: ApiClient;
  readonly locale: string;
  readonly timeZone: string;
}

export function CacheStatusScreen({ store, api, locale, timeZone }: CacheStatusScreenProps): JSX.Element {
  const [status, setStatus] = useState<CacheStatus | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  // Refetch when the folders reload and when the first sync starts or ends, not
  // on every progress tick. Refresh covers the rest.
  const folders = store.folders.value;
  const syncing = store.syncProgress.value !== null;

  useEffect(() => {
    let current = true;
    api.cacheStatus().then(
      (next) => {
        if (current) {
          setStatus(next);
          setError(null);
        }
      },
      (err: unknown) => {
        if (current) {
          setError((err as Partial<ApiError>).message || strings.status.failed);
        }
      },
    );

    return () => {
      current = false;
    };
  }, [api, folders, syncing, attempt]);

  const count = (n: number): string => formatCount(n, locale);
  const coverage = (cached: number, total: number): string =>
    strings.status.coverage.replace("{cached}", count(cached)).replace("{total}", count(total));
  const usage = (used: number, limit: number): string =>
    strings.status.bodyUsage.replace("{used}", attachmentSize(used)).replace("{limit}", attachmentSize(limit));
  const date = (iso: string): string => formatFullDate(iso, { locale, timeZone });

  return (
    <div class="status">
      <div class="status__header">
        <h1 class="status__title">{strings.status.title}</h1>
        {/* Always present: it also lets a keyboard user reach and scroll the screen. */}
        <button type="button" class="status__button" onClick={() => setAttempt((n) => n + 1)}>
          {strings.status.refresh}
        </button>
      </div>
      {error !== null ? <p class="status__hint" role="alert">{error}</p> : null}
      {status === null ? (
        error === null ? <p class="status__hint" role="status">{strings.status.loading}</p> : null
      ) : (
        <>
          <section class="status__section" aria-labelledby="status-coverage">
            <h2 id="status-coverage" class="status__heading">{strings.status.coverageHeading}</h2>
            <p class="status__hero">{coverage(status.cachedMessages, status.serverMessages)}</p>
            <Meter value={status.cachedMessages} max={status.serverMessages} />
            <p class="status__hint">{strings.status.coverageHint}</p>
          </section>

          <section class="status__section" aria-labelledby="status-totals">
            <h2 id="status-totals" class="status__heading">{strings.status.totalsHeading}</h2>
            <dl class="status__tiles">
              <Tile label={strings.status.conversations} value={count(status.conversations)} />
              <Tile label={strings.status.unread} value={count(status.unread)} />
              <Tile label={strings.status.contacts} value={count(status.contacts)} />
              <Tile label={strings.status.mailBytes} value={attachmentSize(status.mailBytes)} />
              <Tile label={strings.status.bodies} value={count(status.bodies)} />
              <Tile label={strings.status.bodyBytes} value={usage(status.bodyBytes, status.bodyLimitBytes)} />
              <Tile label={strings.status.attachments} value={count(status.attachments)} />
              <Tile label={strings.status.attachmentBytes} value={attachmentSize(status.attachmentBytes)} />
              <Tile label={strings.status.diskBytes} value={attachmentSize(status.diskBytes)} />
              {status.oldest !== undefined ? <Tile label={strings.status.oldest} value={date(status.oldest)} /> : null}
              {status.newest !== undefined ? <Tile label={strings.status.newest} value={date(status.newest)} /> : null}
            </dl>
          </section>

          <section class="status__section" aria-labelledby="status-folders">
            <h2 id="status-folders" class="status__heading">{strings.status.foldersHeading}</h2>
            {status.folders.length === 0 ? (
              <p class="status__hint">{strings.status.empty}</p>
            ) : (
              <ul class="status__folders">
                {status.folders.map((folder) => (
                  <li key={folder.id} class="status__folder">
                    <span class="status__folder-name">{folder.name}</span>
                    <span class="status__folder-count">
                      {coverage(folder.cached, folder.total)}
                      {folder.complete ? "" : ` · ${strings.status.syncing}`}
                    </span>
                    {folder.total > 0 ? <Meter value={folder.cached} max={folder.total} /> : null}
                  </li>
                ))}
              </ul>
            )}
          </section>
        </>
      )}
    </div>
  );
}

/** Meter draws a ratio already written out beside it, so it is hidden from AT. */
function Meter({ value, max }: { readonly value: number; readonly max: number }): JSX.Element {
  // Nothing to fetch is complete; a cache ahead of a stale server count stays full.
  const percent = max > 0 ? Math.min(100, (value / max) * 100) : 100;

  return (
    <span class="status__meter" aria-hidden="true">
      <span class="status__meter-fill" style={{ width: `${percent}%` }} />
    </span>
  );
}

function Tile({ label, value }: { readonly label: string; readonly value: string }): JSX.Element {
  return (
    <div class="status__tile">
      <dt class="status__tile-label">{label}</dt>
      <dd class="status__tile-value">{value}</dd>
    </div>
  );
}
