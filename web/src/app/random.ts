// The injected random source (TESTING.md §4.5, §3.4). Draft keys and temporary
// ids are minted here rather than from Math.random/crypto, so tests use a
// deterministic source and production reads the browser's crypto. This is the
// one module allowed to touch crypto (the ESLint override names it).
export interface RandomSource {
  /** bytes returns n cryptographically random bytes. */
  bytes(n: number): Uint8Array;
}

/** browserRandom is the production source: the Web Crypto CSPRNG. */
export const browserRandom: RandomSource = {
  bytes: (n) => {
    const buf = new Uint8Array(n);
    crypto.getRandomValues(buf);
    return buf;
  },
};

/**
 * hexToken renders n random bytes from source as lowercase hex, for a draft key
 * or a temporary id. A zero-length request still yields a stable empty string.
 */
export function hexToken(source: RandomSource, n: number): string {
  const bytes = source.bytes(n);
  let out = "";

  for (const b of bytes) {
    out += b.toString(16).padStart(2, "0");
  }

  return out;
}
