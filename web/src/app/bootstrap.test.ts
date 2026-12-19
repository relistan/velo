import { beforeEach, describe, expect, it } from "vitest";
import { readBootstrap } from "./bootstrap";

// The bootstrap reader is the SPA half of plan §2.4: the server injects a JSON
// object into the shell, this reads it, and every failure falls back to the
// documented default (custom servers allowed) so `vite dev` works without a
// server injection.
describe("readBootstrap", () => {
  beforeEach(() => {
    document.head.innerHTML = "";
  });

  it("reads the injected allowCustomServers value", () => {
    document.head.innerHTML = '<meta name="velo-bootstrap" content=\'{"allowCustomServers":false}\' />';

    expect(readBootstrap(document)).toEqual({ allowCustomServers: false, signedIn: false });
  });

  it("reads an allowCustomServers=true value", () => {
    document.head.innerHTML = '<meta name="velo-bootstrap" content=\'{"allowCustomServers":true}\' />';

    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });
  });

  it("defaults to true when the tag is absent", () => {
    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });
  });

  it("defaults to true when the value is malformed JSON", () => {
    document.head.innerHTML = '<meta name="velo-bootstrap" content="not json" />';

    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });
  });

  it("defaults to true when the field is missing or the wrong type", () => {
    document.head.innerHTML = '<meta name="velo-bootstrap" content=\'{"other":1}\' />';
    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });

    document.head.innerHTML = '<meta name="velo-bootstrap" content=\'{"allowCustomServers":"yes"}\' />';
    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });
  });

  it("defaults to true when the value is empty or a bare JSON scalar", () => {
    document.head.innerHTML = '<meta name="velo-bootstrap" content="" />';
    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });

    document.head.innerHTML = '<meta name="velo-bootstrap" content="42" />';
    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });
  });

  it("reads the injected signedIn hint", () => {
    document.head.innerHTML =
      '<meta name="velo-bootstrap" content=\'{"allowCustomServers":true,"signedIn":true}\' />';

    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: true });
  });

  it("treats a non-boolean signedIn as false", () => {
    document.head.innerHTML =
      '<meta name="velo-bootstrap" content=\'{"allowCustomServers":true,"signedIn":"yes"}\' />';

    expect(readBootstrap(document)).toEqual({ allowCustomServers: true, signedIn: false });
  });
});
