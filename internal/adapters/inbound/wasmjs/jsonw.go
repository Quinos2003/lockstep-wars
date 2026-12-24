package wasmjs

import "strconv"

// A tiny JSON writer. encoding/json would pull reflect, fmt and os into
// the WASM binary; the view models are small and fixed, so they are
// written by hand. Output is always valid JSON (see view_test.go, which
// decodes it with encoding/json on the host).

type jw struct {
	b     []byte
	comma bool
}

func (w *jw) sep() {
	if w.comma {
		w.b = append(w.b, ',')
	}
	w.comma = true
}

func (w *jw) key(k string) {
	w.sep()
	w.str(k)
	w.b = append(w.b, ':')
	w.comma = false
}

func (w *jw) open(c byte)  { w.sep(); w.b = append(w.b, c); w.comma = false }
func (w *jw) close(c byte) { w.b = append(w.b, c); w.comma = true }

func (w *jw) str(s string) {
	const hex = "0123456789abcdef"
	w.b = append(w.b, '"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			w.b = append(w.b, '\\', byte(r))
		case r < 0x20 || r == 0x2028 || r == 0x2029:
			w.b = append(w.b, '\\', 'u', hex[r>>12&15], hex[r>>8&15], hex[r>>4&15], hex[r&15])
		case r == 0xfffd:
			w.b = append(w.b, "�"...)
		default:
			w.b = append(w.b, string(r)...)
		}
	}
	w.b = append(w.b, '"')
}

func (w *jw) kstr(k, v string) { w.key(k); w.sep(); w.str(v) }
func (w *jw) kint(k string, v int64) {
	w.key(k)
	w.sep()
	w.b = strconv.AppendInt(w.b, v, 10)
}
func (w *jw) kbool(k string, v bool) {
	w.key(k)
	w.sep()
	w.b = strconv.AppendBool(w.b, v)
}
func (w *jw) kopen(k string, c byte) { w.key(k); w.open(c) }
