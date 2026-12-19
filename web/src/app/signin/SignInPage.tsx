import type { JSX } from "preact";
import { useDeps } from "../deps";
import { strings } from "../strings";
import { SignInForm } from "./SignInForm";
import "./signin.css";

// The sign-in page (SPEC.md §5.1, §21.1). At this step it is the whole app:
// the one screen the skeleton milestone allows. The SPA shell and router arrive
// in 014.
export function SignInPage({ onSignedIn }: { readonly onSignedIn: () => void }): JSX.Element {
  useDeps(); // fail loudly if rendered outside AppContext

  return (
    <main class="signin" aria-labelledby="signin-title">
      <div class="signin__card">
        <h1 id="signin-title" class="signin__title">
          {strings.signIn.title}
        </h1>
        <SignInForm onSignedIn={onSignedIn} />
      </div>
    </main>
  );
}
