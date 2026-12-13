// The pure reader for the server-injected bootstrap (plan §2.4). The Velo HTTP
// edge substitutes a JSON object into the `<meta name="velo-bootstrap">` tag at
// serve time (the operator's custom-servers policy, and later more). This module
// is the only place the SPA reads it, so tests drive it with a plain DOM and no
// globals beyond the document.
//
// It is deliberately total: a missing meta, a malformed value or a wrong shape
// yields the documented default (custom servers allowed) so `vite dev`, where no
// server injection happens, still works. Security never depends on this flag —
// the server enforces the policy; the flag only hides a dead option.

/** Bootstrap is the pre-auth payload the server injects into the shell. */
export interface Bootstrap {
  readonly allowCustomServers: boolean;
  /**
   * signedIn is a hint only: cookie presence, never authentication. The server
   * enforces every request, and a stale true just produces a shell the first
   * 401 collapses to sign-in (014, plan §3).
   */
  readonly signedIn: boolean;
}

/**
 * The default used when the tag is absent or malformed: custom servers allowed
 * (so `vite dev` works), and signedIn false (so the sign-in page renders on the
 * first synchronous frame).
 */
const defaultBootstrap: Bootstrap = { allowCustomServers: true, signedIn: false };

/** readBootstrap reads and validates the injected bootstrap from the document. */
export function readBootstrap(doc: Document = document): Bootstrap {
  const meta = doc.querySelector('meta[name="velo-bootstrap"]');
  const raw = meta?.getAttribute("content");
  if (raw === null || raw === undefined || raw === "") {
    return defaultBootstrap;
  }

  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return defaultBootstrap;
  }

  if (typeof parsed !== "object" || parsed === null) {
    return defaultBootstrap;
  }

  const allow = (parsed as { allowCustomServers?: unknown }).allowCustomServers;
  if (typeof allow !== "boolean") {
    return defaultBootstrap;
  }

  // signedIn defaults to false when the field is missing or the wrong type (a
  // stale true is harmless; a wrong false only shows the sign-in form).
  const signedIn = (parsed as { signedIn?: unknown }).signedIn;

  return { allowCustomServers: allow, signedIn: typeof signedIn === "boolean" ? signedIn : false };
}
