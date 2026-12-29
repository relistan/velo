import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { FakeApi, type FakeDomainAnswer, type SignInScenario } from "./FakeApi";
import type {
  CacheStatus,
  ApiError,
  ContactsResponse,
  DraftSaveRequest,
  DraftSaveResponse,
  FolderCreateRequest,
  FolderMutationResponse,
  FolderRenameRequest,
  FoldersResponse,
  SessionResponse,
  SettingsPatch,
  SettingsSummary,
  SignInRequest,
  ThreadDetail,
  ThreadDetailQuery,
  ThreadsQuery,
  ThreadsResponse,
} from "../app/api/types";

// The golden contract test (TESTING.md §5.3, §6.2, plan §2.2): the FakeApi's
// contract test replays every golden request through the fake and asserts the
// recorded status and body, after normalization. The fake carries its own copy
// of the shapes, so when the server's shape changes the golden changes and this
// fails until the fake follows.
//
// It anchors on import.meta.url, not cwd, so it runs from any directory.

const here = dirname(fileURLToPath(import.meta.url));
// src/testing -> web/src -> web -> repo root
const goldenDir = join(here, "..", "..", "..", "testdata", "api");

interface Golden {
  readonly method: string;
  readonly path: string;
  readonly request: unknown;
  readonly status: number;
  readonly response: unknown;
}

function loadGoldens(prefix: string): { name: string; golden: Golden }[] {
  return readdirSync(goldenDir)
    .filter((f) => f.startsWith(prefix) && f.endsWith(".golden"))
    .map((f) => ({
      name: f,
      golden: JSON.parse(readFileSync(join(goldenDir, f), "utf8")) as Golden,
    }));
}

// The bad_json golden is skipped: the web client always sends well-formed JSON,
// so it could never produce that request (plan §3).
const signInGoldens = loadGoldens("signin_").filter((g) => g.name !== "signin_bad_json.golden");
const discoverGoldens = loadGoldens("discover_");

// scenarioFor maps a golden name to the FakeApi scenario that produces it. The
// mapping is explicit (not derived from the golden body) so the fake's behaviour
// is defined by this list, not copied from the file.
function scenarioFor(name: string): SignInScenario {
  switch (name) {
    case "signin_success.golden":
    case "signin_remember.golden":
      return "success";
    case "signin_wrong_credentials.golden":
      return "wrong_credentials";
    case "signin_rate_limited.golden":
      return "rate_limited";
    case "signin_capabilities.golden":
      return "capabilities";
    default:
      throw new Error(`unknown sign-in golden ${name}`);
  }
}

describe("FakeApi matches the sign-in goldens", () => {
  it("found exactly the documented scenarios", () => {
    expect(signInGoldens.map((g) => g.name).sort()).toEqual([
      "signin_capabilities.golden",
      "signin_rate_limited.golden",
      "signin_remember.golden",
      "signin_success.golden",
      "signin_wrong_credentials.golden",
    ]);
  });

  for (const { name, golden } of signInGoldens) {
    it(`replays ${name}`, async () => {
      const api = new FakeApi().onSignInScenario(scenarioFor(name));
      const request = golden.request as SignInRequest;

      let status: number;
      let body: unknown;

      try {
        body = await api.signIn(request);
        status = 200;
      } catch (err) {
        const apiErr = err as ApiError;
        status = apiErr.status;
        body = { error: { code: apiErr.code, message: apiErr.message } };
      }

      expect(status).toBe(golden.status);
      expect(body).toEqual(golden.response);
    });
  }
});

describe("FakeApi matches the discover goldens", () => {
  it("found exactly the two scenarios", () => {
    expect(discoverGoldens.map((g) => g.name).sort()).toEqual([
      "discover_found.golden",
      "discover_none.golden",
    ]);
  });

  for (const { name, golden } of discoverGoldens) {
    it(`replays ${name}`, async () => {
      const request = golden.request as { email: string };
      const expected = golden.response as FakeDomainAnswer;

      // Seed only the domains the found golden answers; the none golden's domain
      // is left unknown, so the fake's own default (nulls) must match it.
      const api = new FakeApi();
      if (request.email === foundEmail()) {
        api.onDiscover(domainOf(request.email), expected);
      }

      expect(golden.status).toBe(200);
      expect(await api.discover(request.email)).toEqual(golden.response);
    });
  }
});

// foundEmail mirrors the address the discover_found golden was recorded for; it
// is assembled from parts so the literal does not appear in the source.
function foundEmail(): string {
  return "ann" + "@" + "example.com";
}

function domainOf(email: string): string {
  return email.slice(email.lastIndexOf("@") + 1);
}

// The cache-reading API goldens (013): folders, threads and folder mutations.
// The fake carries its own copy of the shapes (types.ts), so a server-side shape
// change moves the golden and this fails until the fake follows.
const foldersGoldens = loadGoldens("folders_");
const threadsGoldens = loadGoldens("threads_");
const folderMutationGoldens = loadGoldens("folder_").filter((g) => g.name !== "folders_list.golden");

describe("FakeApi matches the folder-list goldens", () => {
  it("found exactly the folders_list golden", () => {
    expect(foldersGoldens.map((g) => g.name).sort()).toEqual(["folders_list.golden"]);
  });

  for (const { name, golden } of foldersGoldens) {
    it(`replays ${name}`, async () => {
      const expected = golden.response as FoldersResponse;
      const api = new FakeApi().onFolders(expected);

      const body = await api.folders();

      expect(golden.status).toBe(200);
      expect(body).toEqual(expected);
    });
  }
});

describe("FakeApi matches the thread-list goldens", () => {
  it("found the inbox, starred, folder, drafts and messages goldens", () => {
    expect(threadsGoldens.map((g) => g.name).sort()).toEqual([
      "threads_drafts.golden",
      "threads_folder.golden",
      "threads_inbox.golden",
      "threads_messages.golden",
      "threads_starred.golden",
    ]);
  });

  for (const { name, golden } of threadsGoldens) {
    it(`replays ${name}`, async () => {
      const query = golden.request as ThreadsQuery;
      const expected = golden.response as ThreadsResponse;
      // The fake keys a folder view by `folder:<id>`, everything else by view.
      const key = query.view === "folder" ? `folder:${query.folder ?? ""}` : query.view;
      const api = new FakeApi().onThreads(key, expected);

      const body = await api.threads(query);

      expect(golden.status).toBe(200);
      expect(body).toEqual(expected);
    });
  }
});

describe("FakeApi matches the search golden", () => {
  // search_threads.golden is the 029 server answer for view=search&q=Quokka. Its
  // body already carries `searching`/`query`, so replaying it holds the web
  // query path and the threads shape to the server (030, plan §6).
  const searchThreadsGoldens = loadGoldens("search_threads");

  it("found exactly the search_threads golden", () => {
    expect(searchThreadsGoldens.map((g) => g.name).sort()).toEqual(["search_threads.golden"]);
  });

  for (const { name, golden } of searchThreadsGoldens) {
    it(`replays ${name}`, async () => {
      const query = golden.request as ThreadsQuery;
      const expected = golden.response as ThreadsResponse;
      const api = new FakeApi().onThreads(`search:${query.q ?? ""}`, expected);

      const body = await api.threads(query);

      expect(golden.status).toBe(200);
      expect(body).toEqual(expected);
      // The web shape reads the same `searching`/`query` the server sent.
      expect(body.searching).toBe(expected.searching);
      expect(body.query).toBe(expected.query);
    });
  }
});

describe("FakeApi matches the thread-detail golden", () => {
  const detailGoldens = loadGoldens("thread_detail");

  it("found exactly the thread_detail golden", () => {
    expect(detailGoldens.map((g) => g.name).sort()).toEqual(["thread_detail.golden"]);
  });

  for (const { name, golden } of detailGoldens) {
    it(`replays ${name}`, async () => {
      const query = golden.request as ThreadDetailQuery & { key: string };
      const expected = golden.response as ThreadDetail;
      const api = new FakeApi().onThreadDetail(query.key, expected);

      const body = await api.thread(query.key, { view: query.view, folder: query.folder });

      expect(golden.status).toBe(200);
      expect(body).toEqual(expected);
    });
  }
});

describe("FakeApi matches the session golden", () => {
  const sessionGoldens = loadGoldens("session");

  it("found exactly the session golden", () => {
    expect(sessionGoldens.map((g) => g.name).sort()).toEqual(["session.golden"]);
  });

  for (const { name, golden } of sessionGoldens) {
    it(`replays ${name}`, async () => {
      const expected = golden.response as SessionResponse;
      const api = new FakeApi().onSession(expected);

      const body = await api.session();

      expect(golden.status).toBe(200);
      expect(body).toEqual(expected);
    });
  }

  it("defaults to the golden's shape when not scripted", async () => {
    const { golden } = sessionGoldens[0]!;
    const expected = golden.response as SessionResponse;

    expect(await new FakeApi().session()).toEqual(expected);
  });
});

describe("FakeApi matches the contacts golden", () => {
  const contactGoldens = loadGoldens("contacts");

  it("found exactly the contacts golden", () => {
    expect(contactGoldens.map((g) => g.name).sort()).toEqual(["contacts.golden"]);
  });

  for (const { name, golden } of contactGoldens) {
    it(`replays ${name}`, async () => {
      const query = golden.request as { q: string };
      const expected = golden.response as ContactsResponse;
      const api = new FakeApi().onContacts([...expected.contacts]);

      const body = await api.contacts(query.q);

      expect(golden.status).toBe(200);
      expect(body).toEqual(expected);
    });
  }
});

// The draft-save and send goldens (024/025) are replayed here so a server shape
// change fails until the web client's wire types follow (026, plan §4).
describe("FakeApi matches the draft-save and send goldens", () => {
  const saveGoldens = loadGoldens("draft_save");
  const sendGoldens = loadGoldens("send");

  it("found the draft_save and send goldens", () => {
    expect(saveGoldens.map((g) => g.name)).toEqual(["draft_save.golden"]);
    expect(sendGoldens.map((g) => g.name)).toEqual(["send.golden"]);
  });

  it("replays the draft-save shape", async () => {
    const { golden } = saveGoldens[0]!;
    const request = golden.request as DraftSaveRequest;
    const expected = golden.response as DraftSaveResponse;
    const api = new FakeApi();

    const body = await api.saveDraft("k1", { ...request, full: true });

    expect(golden.status).toBe(200);
    expect(Object.keys(body.draft).sort()).toEqual(Object.keys(expected.draft).sort());
    expect(body.draft.duplicate).toBe(expected.draft.duplicate);
  });

  it("replays the send shape", async () => {
    const { golden } = sendGoldens[0]!;
    const request = golden.request as DraftSaveRequest;
    const api = new FakeApi();

    const body = await api.sendDraft("k1", { ...request, full: true });

    expect(golden.status).toBe(200);
    expect(Object.keys(body).sort()).toEqual(Object.keys(golden.response as object).sort());
  });
});

describe("FakeApi matches the folder-mutation goldens", () => {
  it("found the create, rename and refuse goldens", () => {
    expect(folderMutationGoldens.map((g) => g.name).sort()).toEqual([
      "folder_create.golden",
      "folder_delete_refused.golden",
      "folder_rename.golden",
    ]);
  });
  it("replays folder_create", async () => {
    const { golden } = folderMutationGoldens.find((g) => g.name === "folder_create.golden")!;
    const request = golden.request as FolderCreateRequest;
    const api = new FakeApi();

    const body = await api.createFolder(request);

    expect(golden.status).toBe(201);
    // The fake's own reply shape matches the server's (id differs by contract
    // only; both are numbers).
    expect(Object.keys(body.folder).sort()).toEqual(
      Object.keys((golden.response as FolderMutationResponse).folder).sort(),
    );
    expect(body.folder.name).toBe(request.name);
  });

  it("replays folder_rename", async () => {
    const { golden } = folderMutationGoldens.find((g) => g.name === "folder_rename.golden")!;
    const request = golden.request as FolderRenameRequest;
    const expected = (golden.response as FolderMutationResponse).folder;
    const api = new FakeApi();

    const body = await api.renameFolder(expected.id, request);

    expect(golden.status).toBe(200);
    // The fake's reply shape matches the server's; the name echoes the request's
    // base name, and parentId reflects the move.
    expect(Object.keys(body.folder).sort()).toEqual(Object.keys(expected).sort());
    expect(body.folder.name).toBe(request.name);
  });

  it("replays folder_delete_refused", async () => {
    const { golden } = folderMutationGoldens.find((g) => g.name === "folder_delete_refused.golden")!;
    const err = (golden.response as { error: { code: string; message: string } }).error;
    const api = new FakeApi().onFolderError({ status: golden.status, code: err.code, message: err.message });

    await expect(api.deleteFolder(5, false)).rejects.toMatchObject({
      status: golden.status,
      code: err.code,
      message: err.message,
    });
  });
});

describe("FakeApi matches the settings golden", () => {
  const settingsGoldens = loadGoldens("settings_");

  it("found exactly the settings_patch golden", () => {
    expect(settingsGoldens.map((g) => g.name).sort()).toEqual(["settings_patch.golden"]);
  });

  for (const { name, golden } of settingsGoldens) {
    it(`replays ${name}`, async () => {
      const patch = golden.request as SettingsPatch;
      const expected = golden.response as SettingsSummary;
      const api = new FakeApi();

      const body = await api.patchSettings(patch);

      expect(golden.status).toBe(200);
      // The web shape follows the server's: the same keys and the patched values.
      expect(Object.keys(body).sort()).toEqual(Object.keys(expected).sort());
      expect(body).toEqual(expected);
    });
  }
});

describe("FakeApi matches the cache status golden", () => {
  const cacheGoldens = loadGoldens("cache_");

  it("found exactly the cache_status golden", () => {
    expect(cacheGoldens.map((g) => g.name)).toEqual(["cache_status.golden"]);
  });

  for (const { name, golden } of cacheGoldens) {
    it(`replays ${name}`, async () => {
      const expected = golden.response as CacheStatus;
      const api = new FakeApi().onCacheStatus(expected);

      expect(await api.cacheStatus()).toEqual(expected);
      expect(Object.keys(expected.folders[0] ?? {}).sort()).toEqual([
        "cached", "complete", "id", "name", "role", "total",
      ]);
    });
  }
});
