import type { EventSourceLike, MessageEventLike } from "../app/events";

// FakeEventSource is the test half of the event-source seam (020, plan §2,
// TESTING §5.1). It records its URL and every listener, and a test drives a
// frame synchronously with push(), which invokes the matching listeners and
// returns after they have run — no timers, no real network, no globals.
type Listener = (ev: MessageEventLike) => void;

export class FakeEventSource implements EventSourceLike {
  readonly url: string;
  closed = false;

  private readonly listeners = new Map<string, Set<Listener>>();

  constructor(url: string) {
    this.url = url;
  }

  addEventListener(type: string, listener: Listener): void {
    let set = this.listeners.get(type);
    if (set === undefined) {
      set = new Set();
      this.listeners.set(type, set);
    }

    set.add(listener);
  }

  close(): void {
    this.closed = true;
  }

  /** push delivers one `event:`/`data:` frame to its listeners. */
  push(type: string, data: unknown): void {
    const payload = typeof data === "string" ? data : JSON.stringify(data);
    this.dispatch(type, payload);
  }

  /** open delivers the EventSource `open` event (the stream connected). */
  open(): void {
    this.dispatch("open", "");
  }

  /** fail delivers the EventSource `error` event (the stream dropped). */
  fail(): void {
    this.dispatch("error", "");
  }

  private dispatch(type: string, payload: string): void {
    const listeners = this.listeners.get(type);
    if (listeners === undefined) {
      return;
    }

    for (const listener of [...listeners]) {
      listener({ data: payload });
    }
  }

  /** hasListeners reports whether any listener is registered for type. */
  hasListeners(type: string): boolean {
    const set = this.listeners.get(type);
    return set !== undefined && set.size > 0;
  }
}

/** FakeEventSourceFactory records every stream it opens and hands back its fakes. */
export class FakeEventSourceFactory {
  readonly sources: FakeEventSource[] = [];

  /** open creates and records a FakeEventSource for url. */
  open = (url: string): EventSourceLike => {
    const source = new FakeEventSource(url);
    this.sources.push(source);
    return source;
  };

  /** last returns the most recently opened source, or undefined. */
  last(): FakeEventSource | undefined {
    return this.sources[this.sources.length - 1];
  }
}
