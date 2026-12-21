import { screen, waitFor, within } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { render } from "@testing-library/preact";
import { renderApp } from "../../testing/renderApp";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { ToastHost } from "./ToastHost";
import { createShellStore } from "./store";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { strings } from "../strings";
import type { SessionResponse } from "../api/types";

// The toast host inside the shell (020, SPEC §15.2): polite vs assertive
// regions, the 10 s lifetime, and Undo dismissing the toast. Driven by
// FakeEventSource + FakeClock through the real shell (TESTING §12.2).

const session: SessionResponse = {
  user: { id: 42, username: "[REDACTED_EMAIL]" },
  settings: {
    signature: "",
    senderName: "",
    senderAddress: "",
    conversationView: true,
    density: "default",
    pageSize: 50,
    undoSendSeconds: 5,
    images: "ask",
    theme: "system",
    shortcuts: true,
  },
  smtpCredentialsSet: false,
  smtpPasswordSet: false,
};

function signedInApp(api: FakeApi, clock: FakeClock) {
  return renderApp({ api, clock, signedIn: true, path: "/inbox" });
}

describe("toasts", () => {
  it("shows an action_failed toast in the assertive region", async () => {
    const api = new FakeApi().onSession(session).onFolders({ folders: [], delim: "/" }).onThreads("inbox", {
      total: 0,
      items: [],
    });
    const { eventSource } = signedInApp(api, new FakeClock());

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    await waitFor(() => expect(eventSource.last()).toBeTruthy());

    eventSource.last()?.push("action_failed", { action_id: "a1", message: "That message is gone." });

    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText("That message is gone.")).toBeTruthy();
  });

  it("dismisses a toast after 10 s of injected time", async () => {
    const api = new FakeApi().onSession(session).onFolders({ folders: [], delim: "/" }).onThreads("inbox", {
      total: 0,
      items: [],
    });
    const clock = new FakeClock();
    const { eventSource } = signedInApp(api, clock);

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    await waitFor(() => expect(eventSource.last()).toBeTruthy());

    eventSource.last()?.push("action_failed", { action_id: "a1", message: "Gone." });
    expect(await screen.findByText("Gone.")).toBeTruthy();

    clock.advance(9_999);
    expect(screen.queryByText("Gone.")).not.toBeNull();

    clock.advance(1);
    await waitFor(() => expect(screen.queryByText("Gone.")).toBeNull());
  });

  it("dismisses a toast from its close control", async () => {
    const api = new FakeApi().onSession(session).onFolders({ folders: [], delim: "/" }).onThreads("inbox", {
      total: 0,
      items: [],
    });
    const { eventSource } = signedInApp(api, new FakeClock());

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    await waitFor(() => expect(eventSource.last()).toBeTruthy());

    eventSource.last()?.push("action_failed", { action_id: "a1", message: "Gone." });

    const alert = await screen.findByRole("alert");
    // No Undo is supplied for an action_failed toast; the dismiss control works.
    expect(within(alert).queryByRole("button", { name: strings.toast.undo })).toBeNull();

    const user = userEvent.setup({ delay: null });
    await user.click(within(alert).getByRole("button", { name: strings.toast.dismiss }));

    await waitFor(() => expect(screen.queryByText("Gone.")).toBeNull());
  });
});

describe("toast secondary action", () => {
  it("renders an action button that runs then dismisses the toast", async () => {
    const clock = new FakeClock();
    const store = createShellStore({
      api: new FakeApi(),
      navigation: new FakeNavigation("/inbox"),
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
    });
    let ran = 0;
    store.showToast("Message sent.", { undo: () => undefined, action: { label: strings.toast.viewMessage, run: () => (ran += 1) } });

    const user = userEvent.setup({ delay: null });
    render(<ToastHost store={store} />);

    const button = screen.getByRole("button", { name: strings.toast.viewMessage });
    await user.click(button);

    expect(ran).toBe(1);
    await waitFor(() => expect(screen.queryByText("Message sent.")).toBeNull());
    store.dispose();
  });
});
