package testsupport

import "testing"

func TestRandomIsDeterministic(t *testing.T) {
	t.Parallel()

	a := Random(t)
	b := Random(t)

	for i := 0; i < 10; i++ {
		av := a.Int63()
		bv := b.Int63()
		if av != bv {
			t.Fatalf("sequences diverged at %d: %d != %d", i, av, bv)
		}
	}
}

// namedTB is a minimal TB with a fixed name. Using it instead of a live subtest
// lets the name-seeding property be compared directly: the two draws are taken
// in this function body, not in a parallel subtest that has not run yet.
type namedTB struct {
	name string
}

func (n namedTB) Helper() {}

func (n namedTB) Name() string { return n.name }

func (n namedTB) Logf(string, ...any) {}

func TestRandomDiffersByName(t *testing.T) {
	t.Parallel()

	a := Random(namedTB{name: "TestExample/alpha"}).Int63()
	b := Random(namedTB{name: "TestExample/beta"}).Int63()

	if a == b {
		t.Errorf("differently-named tests produced the same first draw (%d)", a)
	}
}

func TestRandomSameNameSameSeed(t *testing.T) {
	t.Parallel()

	a := Random(namedTB{name: "TestExample/case"}).Int63()
	b := Random(namedTB{name: "TestExample/case"}).Int63()

	if a != b {
		t.Errorf("same test name produced different draws: %d != %d", a, b)
	}
}
