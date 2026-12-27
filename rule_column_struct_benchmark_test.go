// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/xgfone/go-sqlx/dialect"
	"github.com/xgfone/go-sqlx/internal/rowbind"
	"github.com/xgfone/go-sqlx/sqltype"
)

// Reuse a boxed driver.Value to isolate rule overhead from encoder allocations.
type structRuleBenchmarkValue struct{ Text driver.Value }

func (v structRuleBenchmarkValue) Value() (driver.Value, error) { return v.Text, nil }

type structRuleBenchmarkLargeValue struct {
	Text driver.Value
	Data [256]byte
}

func (v structRuleBenchmarkLargeValue) Value() (driver.Value, error) { return v.Text, nil }

type structRuleBenchmarkLargePointerValue structRuleBenchmarkLargeValue

func (v *structRuleBenchmarkLargePointerValue) Value() (driver.Value, error) { return v.Text, nil }

type structRuleBenchmarkPointerValue struct{ Text driver.Value }

func (v *structRuleBenchmarkPointerValue) Value() (driver.Value, error) { return v.Text, nil }

type structRuleBenchmarkString struct {
	Value string `sql:"value,maxlen=64"`
}

type structRuleBenchmarkDefinedString string

type structRuleBenchmarkPointerField struct {
	Value *structRuleBenchmarkPointerValue `sql:"value,maxlen=64"`
}

type structRuleBenchmarkPointerRecord struct {
	Value structRuleBenchmarkPointerValue `sql:"value,maxlen=64"`
}

var structRuleBenchmarkResult any

var structRuleBenchmarkError error

var structRuleBuildQuery string

var structRuleBuildArgs []any

func benchmarkStructColumn[T any](b *testing.B, input any) {
	b.Helper()
	column, err := RuleColumnFromStruct[T]("value")
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	for b.Loop() {
		structRuleBenchmarkResult, structRuleBenchmarkError = column.Apply(input)
	}

	if structRuleBenchmarkError != nil {
		b.Fatal(structRuleBenchmarkError)
	}
}

func BenchmarkRuleColumnFromStructApply(b *testing.B) {
	b.Run("string", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkString](b, "alice")
	})
	b.Run("string_pointer", func(b *testing.B) {
		value := "alice"
		benchmarkStructColumn[structRuleBenchmarkString](b, &value)
	})
	b.Run("defined_string", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkString](b, structRuleBenchmarkDefinedString("alice"))
	})
	b.Run("defined_string_pointer", func(b *testing.B) {
		value := structRuleBenchmarkDefinedString("alice")
		benchmarkStructColumn[structRuleBenchmarkString](b, &value)
	})
	b.Run("valuer", func(b *testing.B) {
		type record struct {
			Value structRuleBenchmarkValue `sql:"value,maxlen=64"`
		}
		benchmarkStructColumn[record](b, structRuleBenchmarkValue{"alice"})
	})
	b.Run("valuer_pointer", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkString](b, &structRuleBenchmarkValue{"alice"})
	})
	b.Run("valuer_large", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkString](b, structRuleBenchmarkLargeValue{Text: "alice"})
	})
	b.Run("valuer_large_pointer", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkString](b, &structRuleBenchmarkLargeValue{Text: "alice"})
	})
	b.Run("pointer_only_large", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkString](b, &structRuleBenchmarkLargePointerValue{Text: "alice"})
	})
	b.Run("pointer_only_value", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkPointerRecord](b, structRuleBenchmarkPointerValue{"alice"})
	})
	b.Run("pointer_only_pointer", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkPointerField](b, &structRuleBenchmarkPointerValue{"alice"})
	})
	b.Run("pointer_only_other_type", func(b *testing.B) {
		benchmarkStructColumn[structRuleBenchmarkString](b, structRuleBenchmarkPointerValue{"alice"})
	})
	b.Run("named_pointer", func(b *testing.B) {
		type namedPointer *structRuleBenchmarkPointerValue
		value := namedPointer(&structRuleBenchmarkPointerValue{"alice"})
		benchmarkStructColumn[structRuleBenchmarkString](b, value)
	})
	b.Run("interface_pointer", func(b *testing.B) {
		var value driver.Valuer = &structRuleBenchmarkPointerValue{"alice"}
		benchmarkStructColumn[structRuleBenchmarkString](b, &value)
	})
	b.Run("any_pointer", func(b *testing.B) {
		var value any = &structRuleBenchmarkPointerValue{"alice"}
		benchmarkStructColumn[structRuleBenchmarkString](b, &value)
	})
	b.Run("pointer_chain", func(b *testing.B) {
		type record struct {
			Value **structRuleBenchmarkPointerValue `sql:"value,maxlen=64"`
		}
		value := &structRuleBenchmarkPointerValue{"alice"}
		benchmarkStructColumn[record](b, &value)
	})
	b.Run("pointer_chain_5", func(b *testing.B) {
		type record struct {
			Value *****structRuleBenchmarkPointerValue `sql:"value,maxlen=64"`
		}
		p1 := &structRuleBenchmarkPointerValue{"alice"}
		p2 := &p1
		p3 := &p2
		p4 := &p3
		benchmarkStructColumn[record](b, &p4)
	})
	b.Run("pointer_chain_nil", func(b *testing.B) {
		type record struct {
			Value ***structRuleBenchmarkPointerValue `sql:"value,maxlen=64"`
		}
		var p1 *structRuleBenchmarkPointerValue
		p2 := &p1
		benchmarkStructColumn[record](b, &p2)
	})
	b.Run("named_pointer_chain", func(b *testing.B) {
		type namedPointer *structRuleBenchmarkPointerValue
		type namedChain *namedPointer
		type record struct {
			Value *namedChain `sql:"value,maxlen=64"`
		}
		p1 := namedPointer(&structRuleBenchmarkPointerValue{"alice"})
		p2 := namedChain(&p1)
		benchmarkStructColumn[record](b, &p2)
	})
	b.Run("interface_chain", func(b *testing.B) {
		type record struct {
			Value **driver.Valuer `sql:"value,maxlen=64"`
		}
		var value driver.Valuer = &structRuleBenchmarkPointerValue{"alice"}
		p1 := &value
		benchmarkStructColumn[record](b, &p1)
	})
	b.Run("json", func(b *testing.B) {
		type record struct {
			Value sqltype.JSON[[]string] `sql:"value,maxlen=64"`
		}
		benchmarkStructColumn[record](b, sqltype.JSON[[]string]{V: []string{"go", "sqlx"}})
	})
}

func benchmarkStructField[T any](b *testing.B, model *T) {
	b.Helper()
	meta, err := rowbind.Describe(reflect.TypeFor[T]())
	if err != nil {
		b.Fatal(err)
	}

	field := meta.Field("value")
	v := reflect.ValueOf(model).Elem().FieldByIndex(field.Indexes)
	b.ReportAllocs()
	for b.Loop() {
		structRuleBenchmarkResult = insertLimitedString(v, field)
	}
}

func BenchmarkStructRuleFieldRead(b *testing.B) {
	b.Run("string", func(b *testing.B) {
		benchmarkStructField(b, &structRuleBenchmarkString{"alice"})
	})
	b.Run("valuer", func(b *testing.B) {
		type record struct {
			Value structRuleBenchmarkValue `sql:"value,maxlen=64"`
		}
		benchmarkStructField(b, &record{structRuleBenchmarkValue{"alice"}})
	})
	b.Run("valuer_large", func(b *testing.B) {
		type record struct {
			Value structRuleBenchmarkLargeValue `sql:"value,maxlen=64"`
		}
		benchmarkStructField(b, &record{structRuleBenchmarkLargeValue{Text: "alice"}})
	})
	b.Run("valuer_large_pointer", func(b *testing.B) {
		type record struct {
			Value *structRuleBenchmarkLargeValue `sql:"value,maxlen=64"`
		}
		benchmarkStructField(b, &record{&structRuleBenchmarkLargeValue{Text: "alice"}})
	})
	b.Run("pointer_only_value", func(b *testing.B) {
		benchmarkStructField(b, &structRuleBenchmarkPointerRecord{structRuleBenchmarkPointerValue{"alice"}})
	})
	b.Run("pointer_only_pointer", func(b *testing.B) {
		benchmarkStructField(b, &structRuleBenchmarkPointerField{&structRuleBenchmarkPointerValue{"alice"}})
	})
	b.Run("pointer_chain", func(b *testing.B) {
		type record struct {
			Value **structRuleBenchmarkPointerValue `sql:"value,maxlen=64"`
		}
		value := &structRuleBenchmarkPointerValue{"alice"}
		benchmarkStructField(b, &record{&value})
	})
	b.Run("interface", func(b *testing.B) {
		type record struct {
			Value driver.Valuer `sql:"value,maxlen=64"`
		}
		benchmarkStructField(b, &record{&structRuleBenchmarkPointerValue{"alice"}})
	})
}

// Include rule preprocessing, assignment/condition construction and SQL/argument
// rendering. Input values and model columns are prepared once, as in application
// code that reuses its column definitions. No database I/O is measured.
func BenchmarkStructRuleUpdateBuild(b *testing.B) {
	stringsColumn, err := RuleColumnFromStruct[structRuleBenchmarkString]("value")
	if err != nil {
		b.Fatal(err)
	}

	valuesColumn, err := RuleColumnFromStruct[structRuleBenchmarkPointerRecord]("value")
	if err != nil {
		b.Fatal(err)
	}

	type jsonRecord struct {
		Value sqltype.JSON[[]string] `sql:"value,maxlen=64"`
	}

	jsonColumn, err := RuleColumnFromStruct[jsonRecord]("value")
	if err != nil {
		b.Fatal(err)
	}

	pointer := &structRuleBenchmarkPointerValue{"alice"}
	valuer := &structRuleBenchmarkValue{"alice"}
	var valuerInput any = *valuer
	text := "alice"
	var value any = *pointer
	var jsonInput any = sqltype.JSON[[]string]{V: []string{"go", "sqlx"}}
	for _, tc := range []struct {
		name string
		set  func() Updater
	}{
		{"plain_string", func() Updater { return Set("value", "alice") }},
		{"struct_string", func() Updater { return stringsColumn.Set("alice") }},
		{"valuer", func() Updater { return stringsColumn.Set(valuerInput) }},
		{"valuer_pointer", func() Updater { return stringsColumn.Set(valuer) }},
		{"string_pointer", func() Updater { return stringsColumn.Set(&text) }},
		{"pointer_only_value", func() Updater { return valuesColumn.Set(value) }},
		{"pointer_only_pointer", func() Updater { return valuesColumn.Set(pointer) }},
		{"pointer_only_other_type", func() Updater { return stringsColumn.Set(value) }},
		{"json", func() Updater { return jsonColumn.Set(jsonInput) }},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				q := Update().Table("records").Set(tc.set()).Where(Eq("id", 1)).SetDialect(dialect.Postgres)
				structRuleBuildQuery, structRuleBuildArgs, structRuleBenchmarkError = q.Build()
			}
			if structRuleBenchmarkError != nil {
				b.Fatal(structRuleBenchmarkError)
			}
		})
	}
}

func benchmarkStructInsertBuild[T any](b *testing.B, rows []T) {
	b.Helper()
	plan, err := CompileInsertPlan[T]()
	if err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"structs", "plan"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				q := Insert().Into("records").SetDialect(dialect.Postgres)
				if mode == "plan" {
					if err := plan.AppendTo(q, rows); err != nil {
						b.Fatal(err)
					}
				} else {
					q.Structs(rows)
				}
				structRuleBuildQuery, structRuleBuildArgs, structRuleBenchmarkError = q.Build()
			}
			if structRuleBenchmarkError != nil {
				b.Fatal(structRuleBenchmarkError)
			}
		})
	}
}

func BenchmarkStructRuleInsertBuild100(b *testing.B) {
	type plainRecord struct {
		Value string `sql:"value"`
	}

	plain := make([]plainRecord, 100)
	limited := make([]structRuleBenchmarkString, 100)
	valuers := make([]structRuleBenchmarkPointerRecord, 100)
	pointers := make([]structRuleBenchmarkPointerField, 100)
	for i := range plain {
		plain[i].Value = "alice"
		limited[i].Value = "alice"
		valuers[i].Value.Text = "alice"
		pointers[i].Value = &valuers[i].Value
	}
	b.Run("plain_string", func(b *testing.B) { benchmarkStructInsertBuild(b, plain) })
	b.Run("struct_string", func(b *testing.B) { benchmarkStructInsertBuild(b, limited) })
	b.Run("pointer_only_value", func(b *testing.B) { benchmarkStructInsertBuild(b, valuers) })
	b.Run("pointer_only_pointer", func(b *testing.B) { benchmarkStructInsertBuild(b, pointers) })
}

var structRuleCompareText string

// Compare equivalent validation work on already encoded text through typed,
// interface and public rule-column entry points.
// No serialization or SQL construction is included in this benchmark.
func BenchmarkStructStringLimitComparison(b *testing.B) {
	type workload struct{ name, text string }
	for _, w := range []workload{
		{"ascii_64", strings.Repeat("a", 64)},
		{"ascii_1024", strings.Repeat("a", 1024)},
		{"ascii_32768", strings.Repeat("a", 32768)},
		{"utf8_256r", strings.Repeat("你😀", 128)},
	} {
		b.Run(w.name, func(b *testing.B) {
			var data any = w.text
			for _, rejected := range []bool{false, true} {
				outcome, max := "pass", 65536
				var structColumn RuleColumn
				var err error
				if rejected {
					outcome, max = "reject", 16
					structColumn, err = RuleColumnFromStruct[structRuleSerializationRejectRecord[string]]("value")
				} else {
					structColumn, err = RuleColumnFromStruct[structRuleSerializationPassRecord[string]]("value")
				}
				if err != nil {
					b.Fatal(err)
				}

				limit := sqltype.StringLimit{Max: max}
				column := Column("value").WithValueRule(limit)
				b.Run(outcome, func(b *testing.B) {
					for _, tc := range []struct {
						name string
						run  func()
					}{
						{"StringLimit_ApplyString", func() { structRuleCompareText, structRuleBenchmarkError = limit.ApplyString(w.text) }},
						{"StringLimit_Apply", func() { structRuleBenchmarkResult, structRuleBenchmarkError = limit.Apply(data) }},
						{"RuleColumn_StringLimit", func() { structRuleBenchmarkResult, structRuleBenchmarkError = column.Apply(data) }},
						{"StructRule_string_fast", func() { structRuleBenchmarkResult, structRuleBenchmarkError = structColumn.Apply(data) }},
					} {
						b.Run(tc.name, func(b *testing.B) {
							b.ReportAllocs()
							for b.Loop() {
								tc.run()
							}

							if rejected {
								var length *sqltype.StringLengthError
								if !errors.As(structRuleBenchmarkError, &length) || length.Max != max ||
									length.Actual != utf8.RuneCountInString(w.text) {
									b.Fatalf("incorrect rejection: %v", structRuleBenchmarkError)
								}
							} else if structRuleBenchmarkError != nil {
								b.Fatal(structRuleBenchmarkError)
							} else if tc.name == "StringLimit_ApplyString" {
								if structRuleCompareText != w.text {
									b.Fatal("validated string changed")
								}
							} else if text, ok := structRuleBenchmarkResult.(string); !ok || text != w.text {
								b.Fatal("validated value changed")
							}
						})
					}
				})
			}
		})
	}
}
