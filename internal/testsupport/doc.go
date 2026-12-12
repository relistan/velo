// Package testsupport holds the shared fakes and helpers the test suite builds
// on: a slog handler that records what was logged, a watchdog wait, a
// deterministic random source, and the standard fake clock constructor.
//
// These helpers are maintained like production code. Changing one changes the
// behaviour of every test that uses it, so they are simple, dependency-free and
// deterministic by design (TESTING.md §11.1).
package testsupport
