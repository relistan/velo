import { createContext } from "preact";
import { useContext } from "preact/hooks";
import type { ApiClient } from "./api/types";
import type { Clock } from "./clock";

// The dependency bundle every component reads through context (TESTING.md §4.5,
// plan §2.2): the API client, the clock, and the one operator-policy flag the
// pre-auth page needs. Tests provide their own via renderApp; production passes
// the real ones in main.tsx.
export interface Deps {
  readonly api: ApiClient;
  readonly clock: Clock;
  /**
   * allowCustomServers mirrors the operator's `custom_servers.allow` policy
   * (SPEC.md §4). Security does not depend on it — the server enforces the
   * policy — it only hides a dead option on the sign-in page. Pre-auth there is
   * no endpoint that carries the policy yet, so main.tsx passes true and 007
   * replaces it with the operator's value (plan §2.6).
   */
  readonly allowCustomServers: boolean;
}

export const DepsContext = createContext<Deps | null>(null);

/** useDeps returns the injected dependencies, or throws if none were provided. */
export function useDeps(): Deps {
  const deps = useContext(DepsContext);
  if (deps === null) {
    throw new Error("useDeps: no Deps provided; render inside AppContext");
  }

  return deps;
}
