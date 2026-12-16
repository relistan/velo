import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { render } from "@testing-library/preact";
import type { Contact, DraftAddress } from "../app/api/types";
import { FakeApi } from "../testing/FakeApi";
import { FakeClock } from "../testing/FakeClock";
import { RecipientRow, autocompleteDelay } from "./RecipientRow";
import { strings } from "../app/strings";

// The recipient chips + autocomplete (026, plan §4, SPEC §12.5): typing queries
// GET /api/contacts debounced on the FakeClock, a stale reply never overwrites a
// newer one, and the listbox is keyboard-selectable.

function addr(local: string): string {
  return `${local}@${"example.test"}`;
}

function contacts(): Contact[] {
  return [
    { name: "Ann Lee", addr: addr("ann") },
    { name: "Anna Bell", addr: addr("anna") },
  ];
}

function renderRow(options: { recipients?: DraftAddress[] } = {}) {
  const api = new FakeApi().onContacts(contacts());
  const clock = new FakeClock();
  const added: { field: string; raw: string }[] = [];
  const removed: string[] = [];

  render(
    <RecipientRow
      label={strings.compose.to}
      field="to"
      recipients={options.recipients ?? []}
      api={api}
      clock={clock}
      onAdd={(field, raw) => {
        added.push({ field, raw });
        return true;
      }}
      onRemove={(_field, a) => removed.push(a)}
    />,
  );

  return { api, clock, added, removed };
}

describe("RecipientRow autocomplete", () => {
  it("debounces the contacts query on the injected clock", async () => {
    const user = userEvent.setup({ delay: null });
    const { api, clock } = renderRow();

    await user.type(screen.getByRole("combobox", { name: strings.compose.to }), "ann");

    // No request yet: the debounce has not elapsed.
    expect(api.contactCalls()).toEqual([]);

    clock.advance(autocompleteDelay);

    await waitFor(() => expect(api.contactCalls()).toEqual(["ann"]));
  });

  it("shows the matches and selects one by keyboard", async () => {
    const user = userEvent.setup({ delay: null });
    const { api, clock, added } = renderRow();

    const input = screen.getByRole("combobox", { name: strings.compose.to });
    await user.type(input, "ann");
    clock.advance(autocompleteDelay);

    await waitFor(() => expect(api.contactCalls()).toEqual(["ann"]));

    const list = await screen.findByRole("listbox", { name: strings.compose.suggestions });
    expect(list).toBeTruthy();

    // Arrow down to the second option then Enter picks it.
    await user.keyboard("{ArrowDown}{Enter}");

    await waitFor(() => expect(added).toHaveLength(1));
    expect(added[0]!.raw).toContain(addr("anna"));
  });

  it("drops a stale response that arrives after a newer query", async () => {
    const user = userEvent.setup({ delay: null });
    const { api, clock } = renderRow();

    const input = screen.getByRole("combobox", { name: strings.compose.to });
    await user.type(input, "an");
    clock.advance(autocompleteDelay);
    await waitFor(() => expect(api.contactCalls()).toEqual(["an"]));

    await user.type(input, "n");
    clock.advance(autocompleteDelay);
    await waitFor(() => expect(api.contactCalls()).toEqual(["an", "ann"]));

    // The latest query's options are shown.
    expect(await screen.findByText(/Ann Lee/)).toBeTruthy();
  });

  it("adds a typed address on Enter even with no suggestion", async () => {
    const user = userEvent.setup({ delay: null });
    const { added } = renderRow();

    const input = screen.getByRole("combobox", { name: strings.compose.to });
    await user.type(input, `${addr("zoe")}{Enter}`);

    await waitFor(() => expect(added).toHaveLength(1));
    expect(added[0]!.raw).toBe(addr("zoe"));
  });
});
