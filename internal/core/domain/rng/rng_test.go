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

// Known answers, computed independently (Python port of splitmix64 seeding
// and xorshift64*). Any change here changes every replay and desyncs peers
// on different builds, so these must only move on purpose.
func TestKnownAnswers(t *testing.T) {
	cases := []struct {
		name  string
		r     R
		want  [8]uint64
		state uint64
	}{
		{"New(1)", New(1), [8]uint64{0x4b46a55df3611b9b, 0xd7e1f1410e763ef4, 0x5f14ec66975f9b06, 0x3b2c74fad44d6cdb, 0xdbea40d60760f050, 0x8645ca872e0cd2, 0x203e7e0c16e8a44f, 0x966df4a811c53476}, 0xe216d18a4eaa5a6e},
		{"New(42)", New(42), [8]uint64{0x31b0ece7c4f697a2, 0x9008a3b1cb686f03, 0x7c7173abd97be16f, 0x45672c8c8d6b8c4f, 0xcdbd2cdf34da70ea, 0x94ff5ca2097b7abb, 0x4d524be2727880db, 0xcb9d070c331655a7}, 0xe20b2a2c67c87693},
		{"zero value", R{}, [8]uint64{0xd83b3e29a21487a, 0x54c44c79f1fe9d67, 0xa845f342007a0e78, 0x7d6e0b878a794779, 0x90d8d6e5a10dd485, 0x9de6cf0f6d5a586e, 0xd566404840a2ab9d, 0x674bfece098c4828}, 0x4f71090f8482f848},
	}
	for _, c := range cases {
		r := c.r
		for i, w := range c.want {
			if g := r.Uint64(); g != w {
				t.Fatalf("%s: value %d = %#x, want %#x", c.name, i, g, w)
			}
		}
		if r.State != c.state {
			t.Fatalf("%s: state %#x, want %#x", c.name, r.State, c.state)
		}
	}

	r := New(9)
	for i, w := range []int{2, 5, 1, 0, 5, 5, 4, 4} {
		if g := r.Intn(6); g != w {
			t.Fatalf("Intn(6) draw %d = %d, want %d", i, g, w)
		}
	}
	r = New(9)
	for i, w := range []int{1, 1, 1, 1, 1, 2, 0, -1} {
		if g := r.Range(-2, 2); g != w {
			t.Fatalf("Range(-2,2) draw %d = %d, want %d", i, g, w)
		}
	}
	if r.State != 0xe747a643e60bf644 {
		t.Fatalf("state after Range draws %#x", r.State)
	}
	r = New(5)
	for i := 0; i < 1000; i++ {
		r.Uint64()
	}
	if r.State != 0xeb7131270803de79 {
		t.Fatalf("state after 1000 draws %#x", r.State)
	}
}

func TestRangeEndpoints(t *testing.T) {
	r := New(11)
	lo, hi := false, false
	for i := 0; i < 1000; i++ {
		switch r.Range(-2, 2) {
		case -2:
			lo = true
		case 2:
			hi = true
		}
	}
	if !lo || !hi {
		t.Fatalf("endpoints not reached: lo=%v hi=%v", lo, hi)
	}
	if v := r.Range(5, 5); v != 5 {
		t.Fatalf("Range(5,5) = %d", v)
	}
}

func TestIntnRejectsNonPositive(t *testing.T) {
	for _, n := range []int{0, -1} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("Intn(%d) did not panic", n)
				}
			}()
			r := New(1)
			r.Intn(n)
		}()
	}
	defer func() {
		if recover() == nil {
			t.Fatal("Range(3, 2) did not panic")
		}
	}()
	r := New(1)
	r.Range(3, 2)
}
