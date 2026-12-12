import type { JSX } from "preact";
import { DepsContext, type Deps } from "./deps";
import { IconSprite } from "../design/IconSprite";
import { SignInPage } from "./signin/SignInPage";

// The app root (SPEC.md §15.1). At this step it renders the sign-in page; when
// the SPA shell arrives in 014 it gains the router behind this same Deps seam.
// Dependencies are provided through context, never module-level singletons, so
// each test can render its own app (TESTING.md §4.5, §12.2).
export function App({
  deps,
  onSignedIn,
}: {
  readonly deps: Deps;
  readonly onSignedIn?: () => void;
}): JSX.Element {
  return (
    <DepsContext.Provider value={deps}>
      <IconSprite />
      <SignInPage onSignedIn={onSignedIn ?? (() => undefined)} />
    </DepsContext.Provider>
  );
}
