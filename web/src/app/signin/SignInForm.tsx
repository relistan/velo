import type { JSX } from "preact";
import { useCallback, useRef, useState } from "preact/hooks";
import { useDeps } from "../deps";
import { strings } from "../strings";
import type { ApiError, ServerEndpoint, SignInRequest } from "../api/types";

// The sign-in form (SPEC.md §5.1, §5.6, plan §2.2). It owns the P2-sensitive
// state: the password lives in component state only, never in the URL,
// localStorage, a log line or an error message, and is cleared on success.
//
// Everything the user perceives comes from the strings catalogue; failures show
// the server's own §14.1 message verbatim, except a transport failure, which has
// no server message and uses the one client-invented wording.

type Security = "tls" | "starttls";

interface EndpointFields {
  host: string;
  port: string;
  security: Security;
}

// A field is a group of editable strings for one server; untouched() lets a late
// discover response set only what the user has not since edited (plan §3).
interface EndpointSnapshot {
  host: string;
  port: string;
  security: Security;
}

const initialEndpoint: EndpointFields = { host: "", port: "", security: "tls" };

/**
 * isEmailShaped reports whether s looks like "local@domain.tld": enough to
 * decide whether to attempt a domain lookup, no more.
 */
export function isEmailShaped(s: string): boolean {
  const at = s.lastIndexOf("@");
  if (at <= 0 || at === s.length - 1) {
    return false;
  }

  return s.slice(at + 1).includes(".");
}

/** portOrUndefined parses a port string, or returns undefined when blank/invalid. */
export function portOrUndefined(s: string): number | undefined {
  const trimmed = s.trim();
  if (trimmed === "") {
    return undefined;
  }

  const n = Number(trimmed);
  if (!Number.isInteger(n) || n <= 0 || n > 65535) {
    return undefined;
  }

  return n;
}

/** toEndpoint builds a §5.1 endpoint, or undefined when the host is blank. */
export function toEndpoint(fields: EndpointFields): ServerEndpoint | undefined {
  const host = fields.host.trim();
  const port = portOrUndefined(fields.port);
  if (host === "" || port === undefined) {
    return undefined;
  }

  return { host, port, security: fields.security };
}

/** buildSignInRequest assembles the §5.1 body from the form state. */
export function buildSignInRequest(state: {
  username: string;
  password: string;
  remember: boolean;
  advanced: boolean;
  smtpUsername: string;
  smtpPassword: string;
  imap: EndpointFields;
  smtp: EndpointFields;
}): SignInRequest {
  const req: {
    -readonly [K in keyof SignInRequest]: SignInRequest[K];
  } = {
    username: state.username,
    password: state.password,
    remember: state.remember,
  };

  // The servers block is sent only for an opened Advanced with a usable
  // endpoint; an untouched form never sends one (SPEC.md §5.1).
  if (state.advanced) {
    const imap = toEndpoint(state.imap);
    const smtp = toEndpoint(state.smtp);
    if (imap !== undefined || smtp !== undefined) {
      req.servers = { ...(imap && { imap }), ...(smtp && { smtp }) };
    }
  }

  const smtpUsername = state.smtpUsername.trim();
  if (smtpUsername !== "") {
    req.smtp_username = smtpUsername;
  }

  const smtpPassword = state.smtpPassword.trim();
  if (smtpPassword !== "") {
    req.smtp_password = state.smtpPassword;
  }

  return req;
}

/**
 * errorMessage picks the text to show for a failed sign-in. Only an ApiError
 * (a parsed §14.1 envelope, which carries a numeric status and a code) shows the
 * server's message verbatim; a transport failure (status 0) or any non-envelope
 * throw uses the one client-invented wording, because no server wrote a message.
 */
export function errorMessage(err: unknown): string {
  if (isApiError(err)) {
    if (err.status === 0) {
      return strings.signIn.unreachable;
    }

    if (err.message !== "") {
      return err.message;
    }
  }

  return strings.signIn.unreachable;
}

function isApiError(err: unknown): err is ApiError {
  if (typeof err !== "object" || err === null) {
    return false;
  }

  const candidate = err as Partial<ApiError>;
  return typeof candidate.status === "number" && typeof candidate.code === "string";
}

export function SignInForm({ onSignedIn }: { readonly onSignedIn: () => void }): JSX.Element {
  const { api, allowCustomServers } = useDeps();

  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [remember, setRemember] = useState(false);
  const [advanced, setAdvanced] = useState(false);
  const [imap, setImap] = useState<EndpointFields>(initialEndpoint);
  const [smtp, setSmtp] = useState<EndpointFields>(initialEndpoint);
  const [smtpUsername, setSmtpUsername] = useState("");
  const [smtpPassword, setSmtpPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  // A per-mount guard so a double submit cannot fire two requests, and so a
  // late discover response cannot act after unmount.
  const submittingRef = useRef(false);
  const discoverSeq = useRef(0);

  const onAdvancedToggle = useCallback(
    (open: boolean) => {
      setAdvanced(open);
      if (!open || !isEmailShaped(username)) {
        return;
      }

      // Fires once, on opening, not per keystroke (plan §3). The snapshot is
      // what each field held now; a value the user changes while the request
      // is in flight is left alone.
      const snapshot: { imap: EndpointSnapshot; smtp: EndpointSnapshot } = {
        imap: { ...imap },
        smtp: { ...smtp },
      };
      const seq = ++discoverSeq.current;

      void api.discover(username.trim()).then(
        (answer) => {
          if (seq !== discoverSeq.current) {
            return; // a newer lookup superseded this one
          }

          applyPrefill(answer.imap, snapshot.imap, setImap);
          applyPrefill(answer.smtp, snapshot.smtp, setSmtp);
        },
        () => {
          // A failed prefill is silent: the fields simply stay empty and the
          // user can type them (plan §5).
        },
      );
    },
    [api, username, imap, smtp],
  );

  const onSubmit = useCallback(
    async (event: Event) => {
      event.preventDefault();
      if (submittingRef.current) {
        return;
      }

      if (username.trim() === "") {
        setError(strings.signIn.missingUsername);
        return;
      }

      if (password === "") {
        setError(strings.signIn.missingPassword);
        return;
      }

      submittingRef.current = true;
      setSubmitting(true);
      setError(null);

      try {
        await api.signIn(
          buildSignInRequest({
            username: username.trim(),
            password,
            remember,
            advanced,
            smtpUsername,
            smtpPassword,
            imap,
            smtp,
          }),
        );
        setPassword("");
        onSignedIn();
      } catch (err) {
        setError(errorMessage(err));
      } finally {
        submittingRef.current = false;
        setSubmitting(false);
      }
    },
    [api, username, password, remember, advanced, smtpUsername, smtpPassword, imap, smtp, onSignedIn],
  );

  return (
    <form class="signin__form" onSubmit={onSubmit} noValidate>
      <div class="signin__field">
        <label class="signin__label" for="signin-username">
          {strings.signIn.usernameLabel}
        </label>
        <input
          id="signin-username"
          class="signin__input"
          type="text"
          name="username"
          autoComplete="username"
          value={username}
          onInput={(e) => setUsername((e.currentTarget as HTMLInputElement).value)}
        />
      </div>

      <div class="signin__field">
        <label class="signin__label" for="signin-password">
          {strings.signIn.passwordLabel}
        </label>
        <input
          id="signin-password"
          class="signin__input"
          type="password"
          name="password"
          autoComplete="current-password"
          value={password}
          onInput={(e) => setPassword((e.currentTarget as HTMLInputElement).value)}
        />
      </div>

      <label class="signin__remember">
        <input
          type="checkbox"
          name="remember"
          checked={remember}
          onChange={(e) => setRemember((e.currentTarget as HTMLInputElement).checked)}
        />
        <span>{strings.signIn.rememberLabel}</span>
      </label>

      {/* An assertive live region announces the error to a screen reader
          (SPEC.md §15.8). Kept mounted so the announcement fires on change. */}
      <div class="signin__error" role="alert" aria-live="assertive">
        {error !== null ? error : ""}
      </div>

      <button class="signin__submit" type="submit" disabled={submitting}>
        {submitting ? strings.signIn.submitting : strings.signIn.submit}
      </button>

      {allowCustomServers ? (
        <details class="signin__advanced" onToggle={(e) => onAdvancedToggle((e.currentTarget as HTMLDetailsElement).open)}>
          <summary class="signin__advanced-summary">{strings.signIn.advancedSummary}</summary>
          <p class="signin__advanced-hint">{strings.signIn.advancedHint}</p>

          <fieldset class="signin__servers">
            <legend>{strings.signIn.imapGroup}</legend>
            <EndpointFieldset
              idPrefix="imap"
              hostLabel={strings.signIn.imapHostLabel}
              portLabel={strings.signIn.imapPortLabel}
              securityLabel={strings.signIn.imapSecurityLabel}
              endpoint={imap}
              onChange={setImap}
            />
          </fieldset>

          <fieldset class="signin__servers">
            <legend>{strings.signIn.smtpGroup}</legend>
            <EndpointFieldset
              idPrefix="smtp"
              hostLabel={strings.signIn.smtpHostLabel}
              portLabel={strings.signIn.smtpPortLabel}
              securityLabel={strings.signIn.smtpSecurityLabel}
              endpoint={smtp}
              onChange={setSmtp}
            />
            <div class="signin__field">
              <label class="signin__label" for="signin-smtp-username">
                {strings.signIn.smtpUsernameLabel}
              </label>
              <input
                id="signin-smtp-username"
                class="signin__input"
                type="text"
                autoComplete="off"
                value={smtpUsername}
                onInput={(e) => setSmtpUsername((e.currentTarget as HTMLInputElement).value)}
              />
              <p class="signin__hint">{strings.signIn.smtpUsernameHint}</p>
            </div>
            <div class="signin__field">
              <label class="signin__label" for="signin-smtp-password">
                {strings.signIn.smtpPasswordLabel}
              </label>
              <input
                id="signin-smtp-password"
                class="signin__input"
                type="password"
                autoComplete="off"
                value={smtpPassword}
                onInput={(e) => setSmtpPassword((e.currentTarget as HTMLInputElement).value)}
              />
              <p class="signin__hint">{strings.signIn.smtpPasswordHint}</p>
            </div>
          </fieldset>
        </details>
      ) : null}
    </form>
  );
}

// applyPrefill sets a field group from a resolved endpoint, but only the fields
// the user has not edited since the snapshot was taken (compare-before-set, not
// last-write-wins; plan §3). Only tls/starttls are ever offered (SPEC.md §4).
function applyPrefill(
  endpoint: { host: string; port: number; security: Security } | null,
  snapshot: EndpointSnapshot,
  set: (update: (current: EndpointFields) => EndpointFields) => void,
): void {
  if (endpoint === null) {
    return;
  }

  set((current) => ({
    host: current.host === snapshot.host ? endpoint.host : current.host,
    port: current.port === snapshot.port ? String(endpoint.port) : current.port,
    security: current.security === snapshot.security ? endpoint.security : current.security,
  }));
}

function EndpointFieldset(props: {
  readonly idPrefix: string;
  readonly hostLabel: string;
  readonly portLabel: string;
  readonly securityLabel: string;
  readonly endpoint: EndpointFields;
  readonly onChange: (update: (current: EndpointFields) => EndpointFields) => void;
}): JSX.Element {
  const { idPrefix, hostLabel, portLabel, securityLabel, endpoint, onChange } = props;

  return (
    <>
      <div class="signin__field">
        <label class="signin__label" for={`signin-${idPrefix}-host`}>
          {hostLabel}
        </label>
        <input
          id={`signin-${idPrefix}-host`}
          class="signin__input"
          type="text"
          value={endpoint.host}
          onInput={(e) => {
            const value = (e.currentTarget as HTMLInputElement).value;
            onChange((current) => ({ ...current, host: value }));
          }}
        />
      </div>

      <div class="signin__field">
        <label class="signin__label" for={`signin-${idPrefix}-port`}>
          {portLabel}
        </label>
        <input
          id={`signin-${idPrefix}-port`}
          class="signin__input"
          type="text"
          inputMode="numeric"
          value={endpoint.port}
          onInput={(e) => {
            const value = (e.currentTarget as HTMLInputElement).value;
            onChange((current) => ({ ...current, port: value }));
          }}
        />
      </div>

      <div class="signin__field">
        <label class="signin__label" for={`signin-${idPrefix}-security`}>
          {securityLabel}
        </label>
        <select
          id={`signin-${idPrefix}-security`}
          class="signin__input"
          value={endpoint.security}
          onChange={(e) => {
            const value = (e.currentTarget as HTMLSelectElement).value as Security;
            onChange((current) => ({ ...current, security: value }));
          }}
        >
          {/* Only tls and starttls: "none" is never offered in the UI (SPEC.md §4). */}
          <option value="tls">{strings.signIn.securityTLS}</option>
          <option value="starttls">{strings.signIn.securityStartTLS}</option>
        </select>
      </div>
    </>
  );
}
