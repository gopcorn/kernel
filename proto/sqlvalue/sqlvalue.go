// Package sqlvalue turns Go values into the SqlValue messages that carry SQL
// arguments and result columns over the socket, and back.
package sqlvalue

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"math"
	"reflect"
	"time"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
)

// Encode turns one query argument or column value into a message. It accepts
// nil, booleans, integers, floats, strings, byte slices, time.Time and any
// driver.Valuer. Other types are an error.
func Encode(v any) (*kernelv1.SqlValue, error) {
	switch x := v.(type) {
	case nil:
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Null{Null: true}}, nil
	case bool:
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Boolean{Boolean: x}}, nil
	case string:
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Text{Text: x}}, nil
	case []byte:
		if x == nil {
			return Encode(nil)
		}
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Data{Data: x}}, nil
	case time.Time:
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_TimeNanos{TimeNanos: x.UnixNano()}}, nil
	case float32:
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Float{Float: float64(x)}}, nil
	case float64:
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Float{Float: x}}, nil
	case driver.Valuer:
		dv, err := x.Value()
		if err != nil {
			return nil, err
		}
		return Encode(dv)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Int{Int: rv.Int()}}, nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		u := rv.Uint()
		if u > math.MaxInt64 {
			return nil, fmt.Errorf("sql value %d is too large", u)
		}
		return &kernelv1.SqlValue{Kind: &kernelv1.SqlValue_Int{Int: int64(u)}}, nil
	case reflect.String:
		return Encode(rv.String())
	case reflect.Bool:
		return Encode(rv.Bool())
	case reflect.Float32, reflect.Float64:
		return Encode(rv.Float())
	case reflect.Pointer:
		if rv.IsNil() {
			return Encode(nil)
		}
		return Encode(rv.Elem().Interface())
	}
	return nil, fmt.Errorf("sql value of type %T cannot be sent to the kernel", v)
}

// Normalize makes a column value that a driver returned fit Encode. Types that
// Encode does not know (for example a numeric type) become their text form.
func Normalize(v any) any {
	if _, err := Encode(v); err == nil {
		return v
	}
	if s, ok := v.(fmt.Stringer); ok {
		return s.String()
	}
	return fmt.Sprint(v)
}

// Decode returns the Go value of a message: nil, bool, int64, float64, string,
// []byte or time.Time (in UTC).
func Decode(m *kernelv1.SqlValue) any {
	switch k := m.GetKind().(type) {
	case *kernelv1.SqlValue_Boolean:
		return k.Boolean
	case *kernelv1.SqlValue_Int:
		return k.Int
	case *kernelv1.SqlValue_Float:
		return k.Float
	case *kernelv1.SqlValue_Text:
		return k.Text
	case *kernelv1.SqlValue_Data:
		return k.Data
	case *kernelv1.SqlValue_TimeNanos:
		return time.Unix(0, k.TimeNanos).UTC()
	}
	return nil
}

// Assign copies a decoded value into the pointer dest, as Rows.Scan does. It
// handles pointers to the types Decode returns, to the other integer, float and
// string kinds, to any, to sql.Scanner types, and to pointers (NULL gives nil).
func Assign(dest, v any) error {
	switch d := dest.(type) {
	case *any:
		*d = v
		return nil
	case *[]byte:
		switch x := v.(type) {
		case nil:
			*d = nil
		case []byte:
			*d = append([]byte(nil), x...)
		case string:
			*d = []byte(x)
		default:
			return mismatch(dest, v)
		}
		return nil
	case *string:
		switch x := v.(type) {
		case string:
			*d = x
		case []byte:
			*d = string(x)
		case nil:
			return fmt.Errorf("sql: cannot scan NULL into *string; use *sql.NullString or a pointer")
		default:
			*d = fmt.Sprint(x)
		}
		return nil
	case sql.Scanner:
		return d.Scan(v)
	}
	rv := reflect.ValueOf(dest)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("sql: Scan needs a non-nil pointer, got %T", dest)
	}
	el := rv.Elem()
	if el.Kind() == reflect.Pointer { // **T: NULL gives nil
		if v == nil {
			el.SetZero()
			return nil
		}
		el.Set(reflect.New(el.Type().Elem()))
		return Assign(el.Interface(), v)
	}
	if v == nil {
		return fmt.Errorf("sql: cannot scan NULL into %T", dest)
	}
	switch el.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := v.(int64)
		if !ok || el.OverflowInt(n) {
			return mismatch(dest, v)
		}
		el.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, ok := v.(int64)
		if !ok || n < 0 || el.OverflowUint(uint64(n)) {
			return mismatch(dest, v)
		}
		el.SetUint(uint64(n))
	case reflect.Float32, reflect.Float64:
		switch x := v.(type) {
		case float64:
			el.SetFloat(x)
		case int64:
			el.SetFloat(float64(x))
		default:
			return mismatch(dest, v)
		}
	case reflect.Bool:
		b, ok := v.(bool)
		if !ok {
			if n, isInt := v.(int64); isInt { // MariaDB and SQLite keep booleans as 0 and 1
				b, ok = n != 0, true
			}
		}
		if !ok {
			return mismatch(dest, v)
		}
		el.SetBool(b)
	case reflect.String:
		s, ok := v.(string)
		if !ok {
			return mismatch(dest, v)
		}
		el.SetString(s)
	default:
		if t, ok := v.(time.Time); ok && el.Type() == reflect.TypeFor[time.Time]() {
			el.Set(reflect.ValueOf(t))
			return nil
		}
		return mismatch(dest, v)
	}
	return nil
}

func mismatch(dest, v any) error {
	return fmt.Errorf("sql: cannot scan %T into %T", v, dest)
}
