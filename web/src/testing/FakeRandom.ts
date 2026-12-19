import type { RandomSource } from "../app/random";

// FakeRandom is the deterministic random source for tests (TESTING.md §3.4,
// §4.5). bytes() returns a fixed, count-based sequence so a draft key is stable
// within a test and reproducible across runs. Each test gets its own instance,
// so two compose windows never collide by accident.
export class FakeRandom implements RandomSource {
  private next = 0;

  bytes(n: number): Uint8Array {
    const buf = new Uint8Array(n);
    const base = this.next;
    this.next += n;

    for (let i = 0; i < n; i++) {
      // A simple, deterministic LCG-style fill seeded from the running offset.
      buf[i] = (base + i * 31 + 7) & 0xff;
    }

    return buf;
  }
}
