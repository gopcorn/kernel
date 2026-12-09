package sqlvalue

import (
	"testing"
	"time"
)

// Whatever value a kernel sends and whatever the feature passes to Scan, Assign
// must not crash. It returns an error for a pair that does not fit.
func FuzzAssign(f *testing.F) {
	f.Add(uint8(0), int64(5), 1.5, "text", []byte("b"), uint8(2))
	f.Add(uint8(3), int64(-1), 0.0, "", []byte(nil), uint8(7))
	f.Fuzz(func(t *testing.T, kind uint8, i int64, fl float64, s string, b []byte, dest uint8) {
		var v any
		switch kind % 7 {
		case 0:
			v = i
		case 1:
			v = fl
		case 2:
			v = s
		case 3:
			v = b
		case 4:
			v = i%2 == 0
		case 5:
			v = time.Unix(0, i).UTC()
		}
		var (
			d1 int
			d2 uint8
			d3 float32
			d4 string
			d5 []byte
			d6 bool
			d7 time.Time
			d8 *string
			d9 any
		)
		dests := []any{&d1, &d2, &d3, &d4, &d5, &d6, &d7, &d8, &d9, nil, 5}
		_ = Assign(dests[int(dest)%len(dests)], v)
	})
}

// Encode then Decode keeps integers, strings and bytes as they were.
func FuzzEncodeDecode(f *testing.F) {
	f.Add(int64(1), "a", []byte("b"))
	f.Fuzz(func(t *testing.T, i int64, s string, b []byte) {
		for _, in := range []any{i, s, b} {
			m, err := Encode(in)
			if err != nil {
				t.Fatalf("%T: %v", in, err)
			}
			switch want := in.(type) {
			case int64:
				if Decode(m) != want {
					t.Fatalf("int %d became %v", want, Decode(m))
				}
			case string:
				if Decode(m) != want {
					t.Fatalf("string became %v", Decode(m))
				}
			case []byte:
				got, _ := Decode(m).([]byte)
				if want == nil {
					if Decode(m) != nil {
						t.Fatal("nil bytes must stay nil")
					}
				} else if string(got) != string(want) {
					t.Fatalf("bytes became %v", Decode(m))
				}
			}
		}
	})
}
