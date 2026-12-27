// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"
	"unicode/utf8"

	"github.com/xgfone/go-sqlx/dialect"
	"github.com/xgfone/go-sqlx/sqltype"
)

// These adapters actually encode their contents on every Value call. In
// particular, pointer-only adapters do not return a precomputed driver.Value.
type structRuleSerializationPointerSlice []string

func (v *structRuleSerializationPointerSlice) Value() (driver.Value, error) {
	return sqltype.EncodeJSON(*v)
}

type structRuleSerializationPointerMap map[string]string

func (v *structRuleSerializationPointerMap) Value() (driver.Value, error) {
	return sqltype.EncodeJSON(*v)
}

type structRuleSerializationPassRecord[T any] struct {
	Value T `sql:"value,maxlen=65536"`
}

type structRuleSerializationRejectRecord[T any] struct {
	Value T `sql:"value,maxlen=16"`
}

type structRuleSerializationWorkload struct {
	name     string
	count    int
	chars    int
	alphabet []rune
}

var structRuleSerializationQuery string
var structRuleSerializationArgs []any
var structRuleSerializationValue any
var structRuleSerializationErr error

func structRuleSerializationWorkloads() []structRuleSerializationWorkload {
	var cases []structRuleSerializationWorkload
	for _, count := range []int{1, 8, 64} {
		for _, chars := range []int{32, 128, 512} {
			cases = append(cases, structRuleSerializationWorkload{
				name: fmt.Sprintf("n%d_l%d", count, chars), count: count, chars: chars,
				alphabet: []rune("abcdefgh"),
			})
		}
	}
	return append(cases,
		structRuleSerializationWorkload{"n256_l128", 256, 128, []rune("abcdefgh")},
		structRuleSerializationWorkload{"utf8_n8_l32", 8, 32, []rune("你😀界")},
		structRuleSerializationWorkload{"escaped_n8_l32", 8, 32, []rune{'"', '\\', '\n'}},
	)
}

func structRuleSerializationPayload(w structRuleSerializationWorkload) ([]string, map[string]string) {
	values := make([]string, w.count)
	object := make(map[string]string, w.count)
	for i := range values {
		text := []rune(fmt.Sprintf("%03d", i))
		for len(text) < w.chars {
			text = append(text, w.alphabet[(len(text)-3)%len(w.alphabet)])
		}
		values[i] = string(text)
		object[fmt.Sprintf("k%03d", i)] = values[i]
	}
	return values, object
}

func structRuleSerializationEncoder[T any](b *testing.B, value *T) driver.Valuer {
	b.Helper()
	if v, ok := any(*value).(driver.Valuer); ok {
		return v
	}
	if v, ok := any(value).(driver.Valuer); ok {
		return v
	}
	b.Fatalf("no Valuer for %T", *value)
	return nil
}

func structRuleSerializationCheck(b *testing.B, rejected bool, encoded string, args []any, err error) {
	b.Helper()
	if rejected {
		var length *sqltype.StringLengthError
		if !errors.As(err, &length) ||
			length.Actual != utf8.RuneCountInString(encoded) ||
			length.Unit != sqltype.Runes || length.Max != 16 {
			b.Fatalf("expected encoded-text overflow, got %v", err)
		}
		if len(args) != 0 {
			b.Fatal("rejected input exposed SQL arguments")
		}
		return
	}
	if err != nil || len(args) != 2 { // value plus id for UPDATE; INSERT is normalized below.
		b.Fatalf("unexpected successful result: %#v, %v", args, err)
	}

	text, ok := args[0].(string)
	if !ok || len(text) != len(encoded) ||
		utf8.RuneCountInString(text) != utf8.RuneCountInString(encoded) {
		b.Fatal("encoded output size changed")
	}
}

func benchmarkStructSerializationBuild[M any](b *testing.B, model *M, input any, column RuleColumn, rejected bool, encoded, operation string) {
	b.Helper()
	build := func() {
		if operation == "insert" {
			structRuleSerializationQuery, structRuleSerializationArgs, structRuleSerializationErr = Insert().Into("records").
				Struct(model).SetDialect(dialect.Postgres).Build()
		} else {
			structRuleSerializationQuery, structRuleSerializationArgs, structRuleSerializationErr = Update().Table("records").
				Set(column.Set(input)).Where(Eq("id", 1)).SetDialect(dialect.Postgres).Build()
		}
	}
	check := func() {
		args := structRuleSerializationArgs
		if operation == "insert" && !rejected && len(args) == 1 {
			// Only the validation outside the timed loop normalizes the shape.
			args = []any{args[0], nil}
		}
		structRuleSerializationCheck(b, rejected, encoded, args, structRuleSerializationErr)
	}
	build()
	check()
	b.ReportAllocs()
	for b.Loop() {
		build()
	}
	check()
	b.ReportMetric(float64(len(encoded)), "encoded_B")
	b.ReportMetric(float64(utf8.RuneCountInString(encoded)), "encoded_runes")
}

func benchmarkStructSerializationValue[T any](b *testing.B, value T) {
	b.Helper()
	encoder := structRuleSerializationEncoder(b, &value)
	preview, err := encoder.Value()
	if err != nil {
		b.Fatal(err)
	}

	encoded, ok := preview.(string)
	if !ok || utf8.RuneCountInString(encoded) <= 16 || utf8.RuneCountInString(encoded) > 65536 {
		b.Fatalf("fixture does not exercise pass/reject limits: %T, %d runes", preview, utf8.RuneCountInString(encoded))
	}

	b.Run("encode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			structRuleSerializationValue, structRuleSerializationErr = encoder.Value()
		}
		if structRuleSerializationErr != nil {
			b.Fatal(structRuleSerializationErr)
		}
		b.ReportMetric(float64(len(encoded)), "encoded_B")
	})
	for _, rejected := range []bool{false, true} {
		outcome := "pass"
		if rejected {
			outcome = "reject"
		}
		b.Run(outcome, func(b *testing.B) {
			for _, operation := range []string{"insert", "update"} {
				b.Run(operation, func(b *testing.B) {
					var input any = value // Box request data before the timed loop.
					if rejected {
						model := structRuleSerializationRejectRecord[T]{Value: value}
						column, err := RuleColumnFromStruct[structRuleSerializationRejectRecord[T]]("value")
						if err != nil {
							b.Fatal(err)
						}
						benchmarkStructSerializationBuild(b, &model, input, column, true, encoded, operation)
					} else {
						model := structRuleSerializationPassRecord[T]{Value: value}
						column, err := RuleColumnFromStruct[structRuleSerializationPassRecord[T]]("value")
						if err != nil {
							b.Fatal(err)
						}
						benchmarkStructSerializationBuild(b, &model, input, column, false, encoded, operation)
					}
				})
			}
		})
	}
}

// Matrix: element count x per-element Unicode code points, with additional
// multibyte and escaping workloads. Map keys have fixed four-character names.
// Setup, metadata compilation and one preview encoding are outside timing.
// INSERT/UPDATE include real encoding, length rejection and SQL construction.
func BenchmarkStructRuleSerialization(b *testing.B) {
	for _, format := range []string{"json_slice", "json_map", "pointer_slice", "pointer_map", "csv_slice"} {
		b.Run(format, func(b *testing.B) {
			for _, w := range structRuleSerializationWorkloads() {
				b.Run(w.name, func(b *testing.B) {
					values, object := structRuleSerializationPayload(w)
					switch format {
					case "json_slice":
						benchmarkStructSerializationValue(b, sqltype.JSON[[]string]{V: values})
					case "json_map":
						benchmarkStructSerializationValue(b, sqltype.JSONMap[string](object))
					case "pointer_slice":
						benchmarkStructSerializationValue(b, structRuleSerializationPointerSlice(values))
					case "pointer_map":
						benchmarkStructSerializationValue(b, structRuleSerializationPointerMap(object))
					case "csv_slice":
						benchmarkStructSerializationValue(b, sqltype.Strings(values))
					}
				})
			}
		})
	}
}
