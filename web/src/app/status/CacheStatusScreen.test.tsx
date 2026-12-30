import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { FakeViewport } from "../../testing/FakeViewport";
import { strings } from "../strings";
import type { CacheStatus } from "../api/types";

const status: CacheStatus = {
  cachedMessages: 1200,
  serverMessages: 4800,
  unread: 7,
  conversations: 900,
  contacts: 31,
  mailBytes: 3 * 1024 * 1024,
  bodies: 12,
  bodyBytes: 2048,
  bodyLimitBytes: 536870912,
  attachments: 4,
  attachmentBytes: 512,
  diskBytes: 5 * 1024 * 1024,
  oldest: "2024-03-04T10:00:00Z",
  folders: [
    { id: 1, name: "INBOX", role: "inbox", cached: 1200, total: 4800, complete: false },
    { id: 2, name: "Empty", role: null, cached: 0, total: 0, complete: true },
  ],
};

function statusApp(api: FakeApi, path = "/status") {
  api.onFolders({ folders: [], delim: "/" }).onThreads("inbox", { total: 0, items: [] });
  return renderApp({ api, signedIn: true, path });
}

describe("cache status screen", () => {
  it("opens from the top bar beside settings", async () => {
    const user = userEvent.setup({ delay: null });
    const { navigation } = statusApp(new FakeApi().onCacheStatus(status), "/inbox");

    await user.click(await screen.findByRole("button", { name: strings.status.title }));

    await waitFor(() => expect(navigation.path()).toBe("/status"));
    expect(await screen.findByRole("heading", { name: strings.status.title, level: 1 })).toBeTruthy();
  });

  it("opens from the account menu on a narrow screen", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onCacheStatus(status);
    api.onFolders({ folders: [], delim: "/" }).onThreads("inbox", { total: 0, items: [] });
    const viewport = new FakeViewport(true);
    const { navigation } = renderApp({ api, signedIn: true, path: "/inbox", viewport });

    await screen.findByRole("search");
    expect(screen.queryByRole("button", { name: strings.status.title })).toBeNull();
    await user.click(document.querySelector(".topbar__account-button") as HTMLElement);
    await user.click(screen.getByRole("menuitem", { name: strings.status.title }));

    await waitFor(() => expect(navigation.path()).toBe("/status"));
  });

  it("shows coverage overall and per folder, with meters to match", async () => {
    statusApp(new FakeApi().onCacheStatus(status));

    expect(await screen.findByText("1,200 of 4,800", { selector: ".status__hero" })).toBeTruthy();
    expect(screen.getByText(`1,200 of 4,800 · ${strings.status.syncing}`)).toBeTruthy();
    expect(screen.getByText("0 of 0")).toBeTruthy();
    const widths = [...document.querySelectorAll<HTMLElement>(".status__meter-fill")].map((el) => el.style.width);
    expect(widths).toEqual(["25%", "25%"]);
    expect(screen.getByText("3.0 MB")).toBeTruthy();
    expect(screen.getByText("2 KB of 512.0 MB")).toBeTruthy();
    expect(screen.queryByText(strings.status.newest)).toBeNull();
  });

  it("reports a failure and reads again on request", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onCacheStatus({ status: 503, code: "syncing", message: "Still getting your mail ready." }, status);
    statusApp(api);

    expect(await screen.findByText("Still getting your mail ready.")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: strings.status.refresh }));

    expect(await screen.findByRole("heading", { name: strings.status.foldersHeading })).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
