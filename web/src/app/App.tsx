import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";
import type { ApiError, SessionResponse } from "./api/types";
import { DepsContext, type Deps } from "./deps";
import { IconSprite } from "../design/IconSprite";
import { useThemeRoot } from "../design/theme";
import { SignInPage } from "./signin/SignInPage";
import { strings } from "./strings";
import { Shell } from "./shell/Shell";

// The app root (SPEC.md §15.1, plan §2.2/§3). It runs a small state machine:
//   signedOut  — show the sign-in page
//   probing    — signedIn hint is true, waiting on GET /api/session
//   shell      — signed in, the SPA shell is up
//   error      — the probe failed for a non-401 reason (503 syncing, etc.)
// A stale signedIn hint (a cookie that is gone) just produces a shell the first
// 401 collapses to sign-in. Dependencies are provided through context, never
// module-level singletons, so each test can render its own app (TESTING §4.5).
type AppState =
  | { readonly kind: "signedOut" }
  | { readonly kind: "probing" }
  | { readonly kind: "shell"; readonly session: SessionResponse }
  | { readonly kind: "error"; readonly message: string };

export function App({
  deps,
  onSignedIn,
}: {
  readonly deps: Deps;
  readonly onSignedIn?: () => void;
}): JSX.Element {
  const [state, setState] = useState<AppState>(() =>
    deps.signedIn ? { kind: "probing" } : { kind: "signedOut" },
  );
  // The shell reports the live session theme here after a Settings save, so the
  // app root stays the single theme owner (no handoff race, 033 B3).
  const [liveTheme, setLiveTheme] = useState<"system" | "light" | "dark" | null>(null);

  // Theme on the document root (033, SPEC §15.7): the page background, the
  // sign-in screen and native controls follow light/dark, not just the shell.
  // Every pre-shell state — probing (the normal signed-in first load and the
  // window after sign-in), signedOut and error — defaults to `system`, so the
  // first paint is never theme-less (033 B3). In the shell it applies the
  // resolved session setting. App is the single owner: a second owner in
  // ShellBody would run its cleanup after this effect's apply on the mount
  // commit, flashing the pre-shell value (033 B3). ShellBody reports changes.
  const themeSetting =
    state.kind === "shell" ? (liveTheme ?? state.session.settings.theme) : "system";
  useThemeRoot(themeSetting, deps.systemTheme);

  const goSignedOut = (): void => setState({ kind: "signedOut" });

  // Probe the session when the bootstrap hints we are signed in.
  useEffect(() => {
    if (!deps.signedIn) {
      return;
    }

    let cancelled = false;
    deps.api.session().then(
      (session) => {
        if (!cancelled) {
          setState({ kind: "shell", session });
        }
      },
      (err: unknown) => {
        if (cancelled) {
          return;
        }

        const apiErr = err as Partial<ApiError>;
        if (apiErr.status === 401 && apiErr.code === "signed_out") {
          setState({ kind: "signedOut" });
          return;
        }

        setState({ kind: "error", message: apiErr.message ?? strings.shell.loading });
      },
    );

    return () => {
      cancelled = true;
    };
  }, [deps]);

  // After a successful sign-in, fetch the session and show the shell.
  const signedIn = (): void => {
    onSignedIn?.();
    setState({ kind: "probing" });
    deps.api.session().then(
      (session) => setState({ kind: "shell", session }),
      (err: unknown) => {
        const apiErr = err as Partial<ApiError>;
        if (apiErr.status === 401) {
          setState({ kind: "signedOut" });
          return;
        }

        setState({ kind: "error", message: apiErr.message ?? strings.shell.loading });
      },
    );
  };

  return (
    <DepsContext.Provider value={deps}>
      <IconSprite />
      <AppBody
        state={state}
        deps={deps}
        onSignedIn={signedIn}
        onSignedOut={goSignedOut}
        onThemeChange={setLiveTheme}
      />
    </DepsContext.Provider>
  );
}

function AppBody({
  state,
  deps,
  onSignedIn,
  onSignedOut,
  onThemeChange,
}: {
  readonly state: AppState;
  readonly deps: Deps;
  readonly onSignedIn: () => void;
  readonly onSignedOut: () => void;
  readonly onThemeChange: (theme: "system" | "light" | "dark") => void;
}): JSX.Element {
  switch (state.kind) {
    case "signedOut":
      return <SignInPage onSignedIn={onSignedIn} />;
    case "probing":
      return <p class="shell__status">{strings.shell.loading}</p>;
    case "error":
      return (
        <div class="shell__status" role="alert">
          <p>{state.message}</p>
        </div>
      );
    case "shell":
      return (
        <Shell
          session={state.session}
          api={deps.api}
          navigation={deps.navigation}
          clock={deps.clock}
          locale={deps.locale}
          timeZone={deps.timeZone}
          eventSource={deps.eventSource}
          random={deps.random}
          viewport={deps.viewport}
          onSignedOut={onSignedOut}
          onThemeChange={onThemeChange}
        />
      );
  }
}
