package sqlvalue

import (
	"database/sql"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 5, time.UTC)
	for _, in := range []any{nil, true, int(7), int64(-3), uint8(9), 1.5, "hi", []byte("b"), now} {
		m, err := Encode(in)
		if err != nil {
			t.Fatalf("encode %v: %v", in, err)
		}
		out := Decode(m)
		switch want := in.(type) {
		case nil:
			if out != nil {
				t.Fatalf("nil became %v", out)
			}
		case int:
			if out != int64(want) {
				t.Fatalf("%v became %v", in, out)
			}
		case uint8:
			if out != int64(want) {
				t.Fatalf("%v became %v", in, out)
			}
		case []byte:
			if string(out.([]byte)) != string(want) {
				t.Fatalf("%v became %v", in, out)
			}
		case time.Time:
			if !out.(time.Time).Equal(want) {
				t.Fatalf("%v became %v", in, out)
			}
		default:
			if out != in {
				t.Fatalf("%v became %v", in, out)
			}
		}
	}
	if _, err := Encode(struct{}{}); err == nil {
		t.Fatal("a struct must not encode")
	}
}

func TestAssign(t *testing.T) {
	var i int
	var s string
	var f float64
	var b bool
	var p *string
	var ns sql.NullString
	var a any
	var tm time.Time
	now := time.Now().UTC()
	for _, c := range []struct {
		dest, v any
	}{{&i, int64(4)}, {&s, "x"}, {&f, 2.5}, {&f, int64(2)}, {&b, true}, {&b, int64(1)}, {&p, nil}, {&p, "y"}, {&ns, "z"}, {&a, int64(1)}, {&tm, now}} {
		if err := Assign(c.dest, c.v); err != nil {
			t.Fatalf("assign %T <- %v: %v", c.dest, c.v, err)
		}
	}
	if i != 4 || s != "x" || f != 2 || !b || p == nil || *p != "y" || ns.String != "z" || a != int64(1) || !tm.Equal(now) {
		t.Fatal("wrong values", i, s, f, b, p, ns, a, tm)
	}
	if err := Assign(&i, "no"); err == nil {
		t.Fatal("string into int must fail")
	}
	if err := Assign(&s, nil); err == nil {
		t.Fatal("NULL into string must fail")
	}
	var i8 int8
	if err := Assign(&i8, int64(300)); err == nil {
		t.Fatal("overflow must fail")
	}
}
