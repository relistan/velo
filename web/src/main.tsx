import { render } from "preact";
import { App } from "./app/App";
import { readBootstrap } from "./app/bootstrap";
import { realClock } from "./app/clock";
import { HttpApiClient } from "./app/api/http";
import "./design/base.css";

// The SPA entry point (SPEC.md §15.1, §21.1). It wires the real dependencies and
// mounts the app. Once a session exists the server serves the SPA shell (014);
// today the sign-in page is the whole app, and a successful sign-in reloads so
// the server can hand back the authenticated shell.
const root = document.getElementById("app");
if (root !== null) {
  // The server injects the operator's custom-servers policy into the shell; the
  // reader defaults to true when absent (vite dev), so the page still renders
  // (plan §2.4).
  const bootstrap = readBootstrap(document);

  render(
    <App
      deps={{
        api: new HttpApiClient(),
        clock: realClock,
        allowCustomServers: bootstrap.allowCustomServers,
      }}
      onSignedIn={() => {
        window.location.reload();
      }}
    />,
    root,
  );
}
