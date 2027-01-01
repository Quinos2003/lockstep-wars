package sim

import (
	"testing"

	"github.com/Quinos2003/lockstep-wars/internal/core/domain/fixed"
)

// TestStatsTable pins the unit numbers. They are plain data today, but
// every one of them feeds the sim, so a silent edit changes every replay.
func TestStatsTable(t *testing.T) {
	type row struct {
		k                            Kind
		size, hp, sight, cost, train int32
		damage, cooldown             int32
		speed, rng                   fixed.F
	}
	rows := []row{
		{KindHub, 3, 1500, 9, 0, 0, 0, 0, 0, 0},
		{KindFoundry, 2, 800, 7, 150, 120, 0, 0, 0, 0},
		{KindOre, 1, 1, 0, 0, 0, 0, 0, 0, 0},
		{KindDrone, 0, 40, 6, 50, 60, 4, 10, fixed.FromRatio(1, 4), fixed.FromRatio(3, 4)},
		{KindWarden, 0, 160, 7, 100, 90, 14, 10, fixed.FromRatio(1, 5), fixed.FromRatio(3, 4)},
		{KindSpark, 0, 70, 8, 120, 100, 9, 12, fixed.FromRatio(9, 40), fixed.FromInt(5)},
	}
	for _, r := range rows {
		s := StatsOf(r.k)
		got := row{r.k, s.Size, s.HP, s.Sight, s.Cost, s.TrainTicks, s.Damage, s.Cooldown, s.Speed, s.Range}
		if got != r {
			t.Errorf("%v: got %+v, want %+v", r.k, got, r)
		}
	}
	if (StatsOf(kindCount) != Stats{}) {
		t.Fatal("unknown kind has stats")
	}
}

func TestRadius(t *testing.T) {
	cases := []struct {
		k    Kind
		want fixed.F
	}{
		{KindHub, fixed.FromRatio(3, 2)},
		{KindFoundry, fixed.One},
		{KindOre, fixed.Half},
		{KindDrone, fixed.FromRatio(3, 10)},
		{KindSpark, fixed.FromRatio(3, 10)},
	}
	for _, c := range cases {
		e := Entity{Kind: c.k}
		if got := e.Radius(); got != c.want {
			t.Errorf("%v radius %d, want %d", c.k, got, c.want)
		}
	}
}

func TestCanTrain(t *testing.T) {
	hub, foundry := StatsOf(KindHub), StatsOf(KindFoundry)
	if !hub.CanTrain(KindDrone) || hub.CanTrain(KindWarden) {
		t.Fatal("hub trains only drones")
	}
	if !foundry.CanTrain(KindWarden) || !foundry.CanTrain(KindSpark) || foundry.CanTrain(KindDrone) {
		t.Fatal("foundry trains wardens and sparks")
	}
	// Padding must never be trainable.
	if hub.CanTrain(KindNone) || StatsOf(KindDrone).CanTrain(KindNone) {
		t.Fatal("KindNone trainable")
	}
	// A copy cannot reach the shared table.
	s := StatsOf(KindHub)
	s.Trains[0] = KindSpark
	if StatsOf(KindHub).Trains[0] != KindDrone {
		t.Fatal("StatsOf copy aliases the table")
	}
}
