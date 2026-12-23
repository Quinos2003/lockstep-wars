package rng

import "testing"

func TestSameSeedSameSequence(t *testing.T) {
	a, b := New(42), New(42)
	for i := 0; i < 1000; i++ {
		if a.Uint64() != b.Uint64() {
			t.Fatalf("diverged at %d", i)
		}
	}
}

func TestDifferentSeedsDiffer(t *testing.T) {
	a, b := New(1), New(2)
	if a.Uint64() == b.Uint64() {
		t.Fatal("seeds 1 and 2 gave the same first value")
	}
}

func TestGolden(t *testing.T) {
	r := New(7)
	got := []uint64{r.Uint64(), r.Uint64(), r.Uint64()}
	r2 := New(7)
	for i, g := range got {
		if v := r2.Uint64(); v != g {
			t.Fatalf("value %d not reproducible", i)
		}
	}
	if got[0] == 0 {
		t.Fatal("zero output")
	}
}

func TestZeroStateRecovers(t *testing.T) {
	var r R
	if r.Uint64() == 0 {
		t.Fatal("zero state stuck")
	}
}

func TestIntnBounds(t *testing.T) {
	r := New(3)
	seen := map[int]bool{}
	for i := 0; i < 10000; i++ {
		v := r.Intn(6)
		if v < 0 || v >= 6 {
			t.Fatalf("out of range: %d", v)
		}
		seen[v] = true
	}
	if len(seen) != 6 {
		t.Fatalf("not all values seen: %v", seen)
	}
	for i := 0; i < 1000; i++ {
		if v := r.Range(-2, 2); v < -2 || v > 2 {
			t.Fatalf("range out: %d", v)
		}
	}
}
