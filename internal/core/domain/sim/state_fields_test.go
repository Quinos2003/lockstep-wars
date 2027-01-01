package sim

import (
	"reflect"
	"strings"
	"testing"
)

// Fields deliberately left out of the canonical state, with the reason. A
// new field fails TestEveryFieldIsHashedAndDiffed until it is either
// encoded or listed here.
var notEncoded = map[string]string{
	"World.Grid":  "terrain is derived from Seed; Blocked is derived from the entities",
	"World.Fog":   "presentation only and history-dependent, so late joiners would differ",
	"Entity.dmg":  "pending damage, always zero between ticks",
	"World.flows": "flow field cache; each field is a pure function of goal and grid, so dropping the cache changes nothing",
}

// bump changes v to a different value of the same type.
func bump(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Int:
		v.SetInt(v.Int() + 1)
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(v.Uint() + 1)
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Struct:
		bump(t, v.Field(0))
	case reflect.Slice:
		e := reflect.New(v.Type().Elem()).Elem()
		bump(t, e)
		v.Set(reflect.Append(v, e))
	default:
		t.Fatalf("no bump for %v", v.Type())
	}
}

// diffName is the label Diff uses for a Go field name.
func diffName(field string) string {
	switch field {
	case "HP":
		return "hp"
	case "RNG":
		return "rng"
	case "NextID":
		return "nextID"
	}
	return strings.ToLower(field[:1]) + field[1:]
}

func snap(t *testing.T, w *World) Snapshot {
	t.Helper()
	s, err := DecodeSnapshot(w.EncodeState())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// checkField bumps one field through set, then asserts the hash moved and
// that Diff reports exactly one line naming it.
func checkField(t *testing.T, label, name string, set func(w *World) reflect.Value) {
	t.Helper()
	base := New(2, 2)
	run(base, 30)
	w := New(2, 2)
	run(w, 30)
	bump(t, set(w))
	if w.Hash() == base.Hash() {
		t.Errorf("%s: hash unchanged", label)
		return
	}
	if name == "" {
		return
	}
	d := Diff(snap(t, base), snap(t, w), "a", "b")
	if len(d) != 1 || !strings.Contains(d[0], name+": ") {
		t.Errorf("%s: diff %q, want one line naming %q", label, d, name)
	}
}

func TestEveryFieldIsHashedAndDiffed(t *testing.T) {
	seen := map[string]bool{}
	wt := reflect.TypeOf(World{})
	for i := 0; i < wt.NumField(); i++ {
		f := wt.Field(i)
		label := "World." + f.Name
		seen[label] = true
		if _, skip := notEncoded[label]; skip {
			continue
		}
		switch f.Name {
		case "Players", "Entities":
			continue // walked field by field below
		}
		idx := i
		checkField(t, label, diffName(f.Name), func(w *World) reflect.Value {
			return reflect.ValueOf(w).Elem().Field(idx)
		})
	}

	pt := reflect.TypeOf(Player{})
	for i := 0; i < pt.NumField(); i++ {
		f := pt.Field(i)
		label := "Player." + f.Name
		seen[label] = true
		idx := i
		checkField(t, label, "player 1 "+diffName(f.Name), func(w *World) reflect.Value {
			return reflect.ValueOf(&w.Players[1]).Elem().Field(idx)
		})
	}

	et := reflect.TypeOf(Entity{})
	for i := 0; i < et.NumField(); i++ {
		f := et.Field(i)
		label := "Entity." + f.Name
		seen[label] = true
		if _, skip := notEncoded[label]; skip {
			continue
		}
		name := diffName(f.Name)
		if f.Name == "ID" {
			name = "" // an ID change shows as one entity missing on each side
		}
		idx := i
		checkField(t, label, name, func(w *World) reflect.Value {
			// The last entity, so an ID bump keeps IDs ascending.
			return reflect.ValueOf(w.Entities[len(w.Entities)-1]).Elem().Field(idx)
		})
	}

	for label := range notEncoded {
		if !seen[label] {
			t.Errorf("exclusion %s names no field", label)
		}
	}
}

// Diff merges the two ID-sorted entity lists: entities missing on either
// side are reported once each, and matching IDs are compared field by field.
func TestDiffMergesByID(t *testing.T) {
	mk := func(ids ...EntityID) Snapshot {
		var s Snapshot
		for _, id := range ids {
			s.Entities = append(s.Entities, Entity{ID: id, Kind: KindDrone, HP: 40})
		}
		return s
	}
	a, b := mk(1, 2, 3, 5), mk(1, 3, 4, 5)
	b.Entities[3].HP = 39
	got := Diff(a, b, "a", "b")
	want := []string{
		"entity 2 (drone): missing on b",
		"entity 4 (drone): missing on a",
		"entity 5 (drone) hp: a=40 b=39",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("diff\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
