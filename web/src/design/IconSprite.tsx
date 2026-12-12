import { Fragment } from "preact";

// The icon sprite (SPEC.md §15.7): self-hosted Material Symbols (Apache 2.0)
// outlined glyphs, only the ones Velo uses, inlined once so no request leaves
// Velo for an icon font (P4). Later screens add their glyphs here; the sign-in
// page needs none yet, so the sprite is an empty, well-formed shell.
export function IconSprite() {
  return <Fragment />;
}
