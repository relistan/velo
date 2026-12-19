import js from "@eslint/js";
import tsParser from "@typescript-eslint/parser";
import globals from "globals";

// ESLint flat config for the SPA (TESTING.md §12.5). The restricted rules are
// the enforced half of §4.5: direct time, randomness and network reads are
// errors everywhere except the one module that owns each, and tests may never
// sleep or mutate globals.
//
// The patterns intentionally stay errors (never `warn`) so `make lint` fails on
// a regression; the single legitimate sink for each is named by a per-file
// override.

// Patterns that are always forbidden in web/src unless a module owns them.
const noRealTime = [
  {
    selector: "MemberExpression[object.name='Date'][property.name='now']",
    message: "Read time from the injected Clock, not Date.now().",
  },
  {
    selector: "NewExpression[callee.name='Date'][arguments.length=0]",
    message: "Read time from the injected Clock, not new Date().",
  },
  {
    selector: "MemberExpression[object.name='performance'][property.name='now']",
    message: "Read time from the injected Clock, not performance.now().",
  },
  { selector: "CallExpression[callee.name='setTimeout']", message: "Timers come from the injected Clock." },
  { selector: "CallExpression[callee.name='setInterval']", message: "Timers come from the injected Clock." },
  {
    selector: "CallExpression[callee.name='requestIdleCallback']",
    message: "Idle scheduling comes from the injected Clock.",
  },
];

const noRandomness = [
  {
    selector: "MemberExpression[object.name='Math'][property.name='random']",
    message: "Take randomness as a dependency; do not call Math.random().",
  },
  {
    selector: "MemberExpression[object.name='crypto'][property.name='getRandomValues']",
    message: "Take randomness as a dependency.",
  },
  {
    selector: "MemberExpression[object.name='crypto'][property.name='randomUUID']",
    message: "Take randomness as a dependency.",
  },
];

const noNetwork = [
  { selector: "Identifier[name='fetch']", message: "Only the API client may use fetch." },
  { selector: "Identifier[name='XMLHttpRequest']", message: "Only the API client may use XHR." },
  { selector: "Identifier[name='EventSource']", message: "Only the event-source factory may use EventSource." },
  { selector: "Identifier[name='WebSocket']", message: "Velo does not open WebSockets." },
  {
    selector: "MemberExpression[object.name='navigator'][property.name='sendBeacon']",
    message: "Velo sends nothing behind the user's back.",
  },
];

// Test-only patterns.
const noSleepsInTests = [
  { selector: "CallExpression[callee.name='setTimeout']", message: "Tests never sleep." },
  { selector: "CallExpression[callee.name='setInterval']", message: "Tests never poll." },
];

const noGlobalMutationInTests = [
  { selector: "MemberExpression[object.name='vi'][property.name='mock']", message: "No module mocking." },
  { selector: "MemberExpression[object.name='vi'][property.name='stubGlobal']", message: "No global stubbing." },
  { selector: "MemberExpression[object.name='vi'][property.name='useFakeTimers']", message: "Use the FakeClock." },
  {
    // Matches any assignment whose target chain reaches `window`, including a
    // cast form like `(window as …).confirm = …`, which a bare
    // `left.object.name` selector misses (031 review B1).
    selector: "AssignmentExpression > MemberExpression.left Identifier[name='window']",
    message: "No window mutation.",
  },
  {
    selector: "UnaryExpression[operator='delete'] MemberExpression Identifier[name='window']",
    message: "No window mutation.",
  },
  { selector: "AssignmentExpression[left.object.name='process']", message: "No process mutation." },
  { selector: "AssignmentExpression[left.object.name='document']", message: "No document global mutation." },
];

export default [
  js.configs.recommended,
  {
    files: ["**/*.{ts,tsx}"],
    languageOptions: {
      parser: tsParser,
      parserOptions: { ecmaVersion: 2022, sourceType: "module", ecmaFeatures: { jsx: true } },
      globals: { ...globals.browser },
    },
    rules: {
      // TypeScript resolves names; the core no-undef rule cannot see types.
      "no-undef": "off",
      "no-unused-vars": "off",
    },
  },
  {
    // Production source: the §12.5 sinks are errors, each with one owner below.
    files: ["src/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-syntax": ["error", ...noRealTime, ...noRandomness, ...noNetwork],
    },
  },
  {
    // The real Clock owns time.
    files: ["src/app/clock.ts"],
    rules: { "no-restricted-syntax": "off" },
  },
  {
    // The HTTP client owns fetch.
    files: ["src/app/api/http.ts"],
    rules: { "no-restricted-syntax": "off" },
  },
  {
    // The event-source factory owns EventSource (020, plan §2).
    files: ["src/app/events.ts"],
    rules: { "no-restricted-syntax": "off" },
  },
  {
    // The random source owns crypto.getRandomValues (026, TESTING §3.4).
    files: ["src/app/random.ts"],
    rules: { "no-restricted-syntax": "off" },
  },
  {
    // Test code: no sleeps, no global mutation.
    files: ["**/*.test.{ts,tsx}"],
    rules: {
      "no-restricted-syntax": ["error", ...noSleepsInTests, ...noGlobalMutationInTests],
    },
  },
  {
    // The FakeClock is the fake half of the injected Clock; it defines methods
    // named setTimeout/clearTimeout rather than calling them (TESTING §10's
    // FakeClock exception).
    files: ["src/testing/FakeClock.ts"],
    rules: { "no-restricted-syntax": "off" },
  },
  {
    // The shared setup owns the one global mutation (the network guard).
    files: ["src/testing/setup.ts"],
    rules: {
      "no-restricted-syntax": "off",
      "no-restricted-globals": "off",
    },
  },
  {
    ignores: ["dist/**", "node_modules/**"],
  },
];
