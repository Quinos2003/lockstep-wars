package replay

import (
	"bytes"
	"testing"
)

// Replay files may come from anywhere (shared links, the viewer). Decoding
// must not panic, and accepted files must re-encode to the same bytes.
func FuzzDecode(f *testing.F) {
	r, _ := record(3, 2, 40)
	f.Add(r.Encode())
	f.Add([]byte("LSWR"))
	f.Add(append([]byte("LSWR\x01"), make([]byte, 20)...))
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := Decode(b)
		if err != nil {
			return
		}
		if !bytes.Equal(got.Encode(), b) {
			t.Fatal("accepted replay is not canonical")
		}
	})
}
