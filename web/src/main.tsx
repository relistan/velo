import { render } from "preact";
import { App } from "./app/App";
import { readBootstrap } from "./app/bootstrap";
import { realClock } from "./app/clock";
import { browserEventSource } from "./app/events";
import { browserNavigation } from "./app/router/navigation";
import { HttpApiClient } from "./app/api/http";
import { browserRandom } from "./app/random";
import { browserConfirm } from "./app/confirm";
import { browserPrint } from "./app/print";
import { browserSystemTheme } from "./app/systemTheme";
import { browserViewport } from "./app/viewport";
import "./design/base.css";

// The SPA entry point (SPEC.md §15.1, §21.1). It wires the real dependencies and
// mounts the app. The server injects the operator's custom-servers policy and a
// signedIn hint into the shell; a signed-in browser probes GET /api/session and
// the shell renders, a signed-out one shows the sign-in form immediately.
const root = document.getElementById("app");
if (root !== null) {
  const bootstrap = readBootstrap(document);
  const navigation = browserNavigation();

  render(
    <App
      deps={{
        api: new HttpApiClient(),
        clock: realClock,
        allowCustomServers: bootstrap.allowCustomServers,
        signedIn: bootstrap.signedIn,
        navigation,
        // Locale and time zone come from the environment here, at the app root
        // (TESTING §4.5 lets the root read them, not the modules below).
        locale: navigator.language,
        timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone,
        eventSource: browserEventSource,
        random: browserRandom,
        confirm: browserConfirm,
        print: browserPrint,
        // The OS light/dark preference is read here, at the root, and nowhere
        // below (TESTING §4.5, plan §3.2).
        systemTheme: browserSystemTheme(),
        // The 768 px breakpoint is read here too, and only here (TESTING §4.5).
        viewport: browserViewport(),
      }}
      // After a successful sign-in the app fetches the session itself; the page
      // need not reload.
      onSignedIn={() => undefined}
    />,
    root,
  );
}
