package protocol

import (
	"encoding/hex"
	"strings"
	"testing"
)

// goldenMessages are the round-trip messages with their frames, built
// independently with Python's struct.pack. Round-trip alone passes when
// encode and decode both swap two fields; fixed bytes do not.
func TestGoldenFrames(t *testing.T) {
	b := Bundle{Tick: 9, Inputs: []BundleInput{{Player: 1, Seq: 2, Data: []byte{3, 4}}, {Player: 0, Seq: 0, Data: []byte{}}}}
	cases := []struct {
		m   Message
		hex string
	}{
		{Hello{Room: "demo", Name: "ana", Players: 4, Token: "t", Spectate: true}, "010400000064656d6f03000000616e6104010000007401"},
		{Welcome{Slot: 2, Token: "abc", InputDelay: 3, TickRate: 10, Players: 4}, "020203000000616263030a04"},
		{Start{Seed: 77, Names: []string{"a", "b"}}, "034d000000000000000201000000610100000062"},
		{Input{Tick: 5, Seq: 1, Data: []byte{1, 2, 3}}, "04050000000100000003000000010203"},
		{b, "050900000002000102000000020000000304000000000000000000"},
		{Hash{Tick: 4, Hash: 0xdeadbeefcafe}, "0604000000fecaefbeadde0000"},
		{SnapshotRequest{Tick: 12}, "070c000000"},
		{Snapshot{Tick: 12, Data: []byte{9, 9}}, "080c000000020000000909"},
		{DesyncReport{Tick: 12, Lines: []string{"x", "y"}}, "090c0000000200000001000000780100000079"},
		{Catchup{Bundles: []Bundle{b, {Tick: 10}}}, "0a0200000009000000020001020000000200000003040000000000000000000a0000000000"},
		{Error{Text: "nope"}, "0b040000006e6f7065"},
		{Checkpoint{Tick: 299, Data: []byte{1, 2, 3}}, "0c2b01000003000000010203"},
		{Delay{Ticks: 7}, "0d07"},
	}
	for _, c := range cases {
		if got := hex.EncodeToString(Encode(c.m)); got != c.hex {
			t.Errorf("%T\n got %s\nwant %s", c.m, got, c.hex)
		}
	}
}

func TestDecodeEnforcesLimits(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	cmd := func(n int) []byte { return make([]byte, n) }
	inputs := func(n int, player uint8) []BundleInput {
		out := make([]BundleInput, n)
		for i := range out {
			out[i] = BundleInput{Player: player, Seq: uint32(i)}
		}
		return out
	}
	lines := func(n int) []string { return make([]string, n) }
	cases := []struct {
		name string
		m    Message
		ok   bool
	}{
		{"room at limit", Hello{Room: long(MaxNameBytes)}, true},
		{"room over", Hello{Room: long(MaxNameBytes + 1)}, false},
		{"name over", Hello{Name: long(MaxNameBytes + 1)}, false},
		{"token at limit", Hello{Token: long(MaxTokenLen)}, true},
		{"token over", Hello{Token: long(MaxTokenLen + 1)}, false},
		{"hello players at limit", Hello{Players: MaxPlayers}, true},
		{"hello players over", Hello{Players: MaxPlayers + 1}, false},
		{"welcome token over", Welcome{Token: long(MaxTokenLen + 1)}, false},
		{"welcome players over", Welcome{Players: MaxPlayers + 1}, false},
		{"welcome spectator slot", Welcome{Slot: Spectator}, true},
		{"welcome slot over", Welcome{Slot: MaxPlayers}, false},
		{"start names at limit", Start{Names: lines(MaxPlayers)}, true},
		{"start names over", Start{Names: lines(MaxPlayers + 1)}, false},
		{"start name over", Start{Names: []string{long(MaxNameBytes + 1)}}, false},
		{"input at limit", Input{Data: cmd(MaxCommandBytes)}, true},
		{"input over", Input{Data: cmd(MaxCommandBytes + 1)}, false},
		{"bundle at limit", Bundle{Inputs: inputs(MaxBundleInputs, 0)}, true},
		{"bundle over", Bundle{Inputs: inputs(MaxBundleInputs+1, 0)}, false},
		{"bundle player over", Bundle{Inputs: inputs(1, MaxPlayers)}, false},
		{"bundle command over", Bundle{Inputs: []BundleInput{{Data: cmd(MaxCommandBytes + 1)}}}, false},
		{"catchup bundle over", Catchup{Bundles: []Bundle{{Inputs: inputs(MaxBundleInputs+1, 0)}}}, false},
		{"snapshot at limit", Snapshot{Data: cmd(MaxSnapshotBytes)}, true},
		{"snapshot over", Snapshot{Data: cmd(MaxSnapshotBytes + 1)}, false},
		{"checkpoint at limit", Checkpoint{Data: cmd(MaxSnapshotBytes)}, true},
		{"checkpoint over", Checkpoint{Data: cmd(MaxSnapshotBytes + 1)}, false},
		{"desync lines at limit", DesyncReport{Lines: lines(MaxDesyncLines)}, true},
		{"desync lines over", DesyncReport{Lines: lines(MaxDesyncLines + 1)}, false},
		{"desync line over", DesyncReport{Lines: []string{long(MaxTextLen + 1)}}, false},
		{"error text over", Error{Text: long(MaxTextLen + 1)}, false},
		{"welcome delay at limit", Welcome{InputDelay: MaxInputDelay}, true},
		{"welcome delay over", Welcome{InputDelay: MaxInputDelay + 1}, false},
		{"delay at limit", Delay{Ticks: MaxInputDelay}, true},
		{"delay over", Delay{Ticks: MaxInputDelay + 1}, false},
	}
	for _, c := range cases {
		if _, err := Decode(Encode(c.m)); (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok=%v", c.name, err, c.ok)
		}
	}
	if MaxFrameBytes < len(Encode(Snapshot{Tick: 1 << 31, Data: cmd(MaxSnapshotBytes)})) {
		t.Fatal("MaxFrameBytes does not fit the largest snapshot frame")
	}
}

func TestEncodePanicsOnOverflowingCounts(t *testing.T) {
	for _, c := range []struct {
		name string
		m    Message
	}{
		{"bundle inputs", Bundle{Inputs: make([]BundleInput, 0x10000)}},
		{"start names", Start{Names: make([]string, 0x100)}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: encoded a count that wraps", c.name)
				}
			}()
			Encode(c.m)
		}()
	}
}

// A late joiner after an hour gets every bundle in one Catchup frame. This
// pins its size for a busy match: 36,000 ticks, six players each issuing a
// command every second.
func TestHourLongCatchup(t *testing.T) {
	const ticks = 36000
	c := Catchup{Bundles: make([]Bundle, ticks)}
	data := make([]byte, 24) // a move with two units
	for i := range c.Bundles {
		c.Bundles[i].Tick = uint32(i)
		if i%10 == 0 {
			for p := uint8(0); p < MaxPlayers; p++ {
				c.Bundles[i].Inputs = append(c.Bundles[i].Inputs, BundleInput{Player: p, Data: data})
			}
		}
	}
	frame := Encode(c)
	m, err := Decode(frame)
	if err != nil || len(m.(Catchup).Bundles) != ticks {
		t.Fatalf("hour catchup: err %v", err)
	}
	t.Logf("hour-long catchup frame: %d KB", len(frame)/1024)
	if len(frame) > 8<<20 {
		t.Fatalf("catchup frame %d bytes, over 8 MiB", len(frame))
	}
}

// The limits are part of the wire contract with older clients and replay
// files; changing one must be deliberate, so the numbers are pinned here.
func TestLimitValues(t *testing.T) {
	got := []int{MaxCommandBytes, MaxNameLen, MaxNameBytes, MaxTokenLen, MaxTextLen, MaxDesyncLines,
		MaxPlayers, MaxInputsPerPlayerPerTick, MaxBundleInputs, MaxSnapshotBytes, MaxFrameBytes, MaxMatchTicks, MaxInputDelay}
	want := []int{272, 32, 128, 64, 1024, 256, 6, 8, 48, 1 << 20, 1<<20 + 1024, 108000, 20}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("limit %d is %d, pinned at %d", i, got[i], want[i])
		}
	}
}

func TestCatchupBundleCap(t *testing.T) {
	for _, c := range []struct {
		n  int
		ok bool
	}{{MaxMatchTicks, true}, {MaxMatchTicks + 1, false}} {
		cu := Catchup{Bundles: make([]Bundle, c.n)}
		for i := range cu.Bundles {
			cu.Bundles[i].Tick = uint32(i)
		}
		if _, err := Decode(Encode(cu)); (err == nil) != c.ok {
			t.Fatalf("%d bundles: err %v", c.n, err)
		}
	}
}
