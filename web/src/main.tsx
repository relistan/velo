import { render } from "preact";
import { App } from "./app/App";
import { realClock } from "./app/clock";
import { HttpApiClient } from "./app/api/http";
import "./design/base.css";

// The SPA entry point (SPEC.md §15.1, §21.1). It wires the real dependencies and
// mounts the app. Once a session exists the server serves the SPA shell (014);
// today the sign-in page is the whole app, and a successful sign-in reloads so
// the server can hand back the authenticated shell.
const root = document.getElementById("app");
if (root !== null) {
  render(
    <App
      deps={{
        api: new HttpApiClient(),
        clock: realClock,
        // 007 replaces this with the operator's custom_servers.allow policy.
        allowCustomServers: true,
      }}
      onSignedIn={() => {
        window.location.reload();
      }}
    />,
    root,
  );
}
