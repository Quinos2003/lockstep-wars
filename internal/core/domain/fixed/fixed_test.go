package fixed

import "testing"

func TestFromIntAndInt(t *testing.T) {
	for _, i := range []int{0, 1, -1, 7, -7, 1000, -1000, 32767, -32768} {
		if got := FromInt(i).Int(); got != i {
			t.Errorf("FromInt(%d).Int() = %d", i, got)
		}
	}
}

func TestIntFloorsTowardNegativeInfinity(t *testing.T) {
	cases := []struct {
		in   F
		want int
	}{
		{FromRatio(3, 2), 1},
		{FromRatio(-3, 2), -2},
		{FromRatio(-1, 4), -1},
		{FromRatio(1, 4), 0},
	}
	for _, c := range cases {
		if got := c.in.Int(); got != c.want {
			t.Errorf("%d.Int() = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestRound(t *testing.T) {
	cases := []struct {
		in   F
		want int
	}{
		{FromRatio(5, 2), 3},
		{FromRatio(9, 4), 2},
		{FromRatio(-5, 2), -2},
		{FromRatio(-11, 4), -3},
	}
	for _, c := range cases {
		if got := c.in.Round(); got != c.want {
			t.Errorf("%d.Round() = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestMulDiv(t *testing.T) {
	cases := []struct {
		a, b, mul, div F
	}{
		{FromInt(3), FromInt(4), FromInt(12), FromRatio(3, 4)},
		{FromRatio(1, 2), FromRatio(1, 2), FromRatio(1, 4), One},
		{FromInt(-6), FromInt(3), FromInt(-18), FromInt(-2)},
		{FromInt(-6), FromInt(-3), FromInt(18), FromInt(2)},
		{FromInt(100), FromRatio(1, 4), FromInt(25), FromInt(400)},
	}
	for _, c := range cases {
		if got := c.a.Mul(c.b); got != c.mul {
			t.Errorf("%d*%d = %d, want %d", c.a, c.b, got, c.mul)
		}
		if got := c.a.Div(c.b); abs64(int64(got-c.div)) > 16 {
			t.Errorf("%d/%d = %d, want ~%d", c.a, c.b, got, c.div)
		}
	}
}

func TestMulRoundsDownForNegatives(t *testing.T) {
	// -1 raw unit times 0.5 must be -1 raw unit (floor), not 0.
	if got := F(-1).Mul(Half); got != -1 {
		t.Fatalf("got %d, want -1", got)
	}
	if got := F(1).Mul(Half); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}

func TestDivTruncatesTowardZero(t *testing.T) {
	if got := F(-3).Div(FromInt(2)); got != -1 {
		t.Fatalf("got %d, want -1", got)
	}
}

func TestDivByZeroPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	_ = One.Div(0)
}

func TestSqrt(t *testing.T) {
	for i := 0; i <= 300; i++ {
		got := FromInt(i * i).Sqrt()
		if got != FromInt(i) {
			t.Errorf("sqrt(%d) = %d, want %d", i*i, got, FromInt(i))
		}
	}
	if got := FromInt(2).Sqrt(); got != F(92681) { // floor(sqrt(2) * 65536)
		t.Errorf("sqrt(2) = %d", got)
	}
	if FromInt(-4).Sqrt() != 0 {
		t.Error("sqrt of negative should be 0")
	}
}

func TestSqrtIsFloor(t *testing.T) {
	for raw := F(1); raw < FromInt(50); raw += 997 {
		r := raw.Sqrt()
		lo := int64(r) * int64(r)
		hi := (int64(r) + 1) * (int64(r) + 1)
		n := int64(raw) << FracBits
		if lo > n || hi <= n {
			t.Fatalf("sqrt(%d)=%d not floor", raw, r)
		}
	}
}

func TestClampMinMaxAbs(t *testing.T) {
	if Clamp(FromInt(5), 0, FromInt(3)) != FromInt(3) {
		t.Error("clamp hi")
	}
	if Clamp(FromInt(-5), 0, FromInt(3)) != 0 {
		t.Error("clamp lo")
	}
	if FromInt(-2).Abs() != FromInt(2) {
		t.Error("abs")
	}
	if Min(1, 2) != 1 || Max(1, 2) != 2 {
		t.Error("min/max")
	}
}

func TestVec(t *testing.T) {
	a := V(FromInt(3), FromInt(4))
	if a.Len() != FromInt(5) {
		t.Fatalf("len = %d", a.Len())
	}
	if DistSq(a, V(0, 0)) != FromInt(25) {
		t.Fatal("distsq")
	}
	p, done := MoveToward(V(0, 0), a, FromInt(1))
	if done {
		t.Fatal("should not arrive")
	}
	if abs64(int64(p.X-FromRatio(3, 5))) > 2 || abs64(int64(p.Y-FromRatio(4, 5))) > 2 {
		t.Fatalf("moved to %+v", p)
	}
	p, done = MoveToward(V(0, 0), a, FromInt(6))
	if !done || p != a {
		t.Fatal("should arrive exactly")
	}
}

// Same operations must give the same bits every time; this pins a few known
// outputs so a refactor that changes rounding is caught.
func TestGoldenValues(t *testing.T) {
	x := FromRatio(7, 3)
	y := FromRatio(-5, 11)
	got := []F{x.Mul(y), x.Div(y), x.Sqrt(), V(x, y).Len()}
	want := []F{-69508, -336418, 100107, 155791}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("golden[%d] = %d, want %d", i, got[i], want[i])
		}
	}
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
