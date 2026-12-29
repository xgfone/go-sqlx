// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"reflect"
	"strings"
	"testing"

	"github.com/xgfone/go-sqlx/dialect"
	"github.com/xgfone/go-sqlx/sqltype"
)

type lengthTestValuer struct {
	Result driver.Value
	Err    error
	Calls  *int
	Omit   bool
}

func (v lengthTestValuer) Value() (driver.Value, error) {
	if v.Calls != nil {
		*v.Calls++
	}
	return v.Result, v.Err
}

func (v lengthTestValuer) IsZero() bool { return v.Omit }

type lengthPointerText string

func (v *lengthPointerText) Value() (driver.Value, error) {
	if v == nil {
		panic("nil Valuer must not be called")
	}
	return strings.ToUpper(string(*v)), nil
}

// Exercise immediate extraction and plan extraction with the same expectations.
func lengthTestInsert[T any](mode string, model T, columns ...string) (*InsertBuilder, error) {
	b := Insert().Into("items").SetDialect(dialect.Postgres)
	if len(columns) != 0 {
		b.Columns(columns...)
	}

	switch mode {
	case "Struct":
		b.Struct(model)

	case "Structs":
		b.Structs([]T{model})

	case "Plan":
		plan, err := CompileInsertPlan[T](columns...)
		if err != nil {
			return b, err
		}
		if err := plan.AppendTo(b, []T{model}); err != nil {
			return b, err
		}
	}

	return b, nil
}

func TestInsertValuerLimitsSnapshots(t *testing.T) {
	type record struct {
		Text    lengthTestValuer       `sql:"text,maxlen=7,lenunit=utf8bytes"`
		Tags    sqltype.JSON[[]string] `sql:"tags,maxlen=32"`
		Object  sqltype.JSONMap[int]   `sql:"object,maxlen=64"`
		Pointer lengthPointerText      `sql:"pointer,maxlen=3"`
		Null    sql.NullString         `sql:"null,maxlen=0"`
	}
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			model := record{
				Text:    lengthTestValuer{Result: "你😀", Calls: &calls},
				Tags:    sqltype.JSON[[]string]{V: []string{"a", "b"}},
				Object:  sqltype.JSONMap[int]{"x": 1},
				Pointer: "abc",
			}

			// Pointer model inputs also exercise pointer-only Valuers on addressable fields.
			b, err := lengthTestInsert(mode, &model)
			if err != nil || calls != 1 || model.Pointer != "abc" {
				t.Fatal(err, calls, model)
			}

			model.Text.Result, model.Tags.V[0], model.Object["x"], model.Pointer = "too long now", "changed", 9, "changed"
			want := []any{"你😀", `["a","b"]`, `{"x":1}`, "ABC", nil}
			for range 2 {
				checkSQL(t, b, `INSERT INTO "items" ("text", "tags", "object", "pointer", "null") VALUES ($1, $2, $3, $4, $5)`, want...)
			}

			tmpl := mustCompileTemplate(t, b)
			_, args, err := tmpl.Bind()
			if err != nil || !reflect.DeepEqual(args, want) || calls != 1 {
				t.Fatal(args, err, calls)
			}

			// A real database/sql conversion must receive the checked snapshots.
			fixture := &scanFixture{}
			rows := b.SetDB(fixtureDB(t, fixture)).Returning("text").QueryRowsContext(context.Background())
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}

			got := make([]any, len(fixture.received))
			for i, arg := range fixture.received {
				got[i] = arg.Value
			}
			if !reflect.DeepEqual(got, want) || calls != 1 {
				t.Fatal("execution re-encoded values", got, calls)
			}
		})
	}
}

func TestInsertValuerLimitsNullAndOmission(t *testing.T) {
	type child struct {
		Value *lengthPointerText `sql:"value,maxlen=3"`
	}
	type record struct {
		Slice   sqltype.Strings      `sql:"slice,maxlen=0"`
		Map     sqltype.JSONMap[int] `sql:"map,maxlen=2"`
		Pointer **lengthPointerText  `sql:"pointer,maxlen=3"`
		Dynamic driver.Valuer        `sql:"dynamic,maxlen=3"`
		Child   *child               `sql:"child"`
	}

	var pointer *lengthPointerText
	text := lengthPointerText("abc")
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		for _, dynamic := range []driver.Valuer{nil, pointer, &text} {
			model := record{Pointer: &pointer, Dynamic: dynamic}
			b, err := lengthTestInsert(mode, model)
			if err != nil {
				t.Fatal(err)
			}

			var want any
			if dynamic == &text {
				want = "ABC"
			}

			checkSQL(t, b, `INSERT INTO "items" ("slice", "map", "pointer", "dynamic", "child_value") VALUES ($1, $2, $3, $4, $5)`, "", "{}", nil, want, nil)
		}
	}

	type omitted struct {
		Value lengthTestValuer `sql:"value,omitempty,maxlen=0"`
	}

	calls := 0
	model := omitted{lengthTestValuer{Result: "too long", Calls: &calls, Omit: true}}
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		before := calls
		b, err := lengthTestInsert(mode, model)
		if err != nil || calls != before {
			t.Fatal("omitted Valuer was evaluated", err, calls)
		}

		want := `INSERT INTO "items" ("value") VALUES (DEFAULT)`
		if mode == "Struct" {
			want = `INSERT INTO "items" DEFAULT VALUES`
		}

		checkSQL(t, b, want)
		explicit, err := lengthTestInsert(mode, model, "value")
		if err == nil {
			_, _, err = explicit.Build()
		}
		if err == nil {
			t.Fatal("explicit projection must include and validate omitted values")
		}
	}
	if calls != 3 {
		t.Fatal("explicit columns must evaluate each value once", calls)
	}
}

func TestInsertValuerTypedNilWithOmission(t *testing.T) {
	type record struct {
		Text   driver.Valuer `sql:"text,maxlen=3,omitempty"`
		Object driver.Valuer `sql:"object,maxlen=3,omitzero"`
		Absent driver.Valuer `sql:"absent,maxlen=3,omitempty"`
		Empty  driver.Valuer `sql:"empty,maxlen=3,omitzero"`
	}

	model := record{
		Text:   (*sqltype.Strings)(nil),
		Object: (*sqltype.JSONMap[int])(nil),
		Empty:  sqltype.Strings{},
	}
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		t.Run(mode, func(t *testing.T) {
			b, err := lengthTestInsert(mode, model)
			if err != nil {
				t.Fatal(err)
			}

			want := `INSERT INTO "items" ("text", "object", "absent", "empty") VALUES ($1, $2, DEFAULT, DEFAULT)`
			if mode == "Struct" {
				want = `INSERT INTO "items" ("text", "object") VALUES ($1, $2)`
			}
			checkSQL(t, b, want, nil, nil)

			b, err = lengthTestInsert(mode, model, "text", "object", "absent", "empty")
			if err != nil {
				t.Fatal(err)
			}
			checkSQL(t, b, `INSERT INTO "items" ("text", "object", "absent", "empty") VALUES ($1, $2, $3, $4)`,
				nil, nil, nil, "")
		})
	}
}

type optionalInsertText struct{ sql.NullString }

func (v *optionalInsertText) IsZero() bool { return v == nil || !v.Valid }

func TestInsertValuerTypedNilPointerIsZero(t *testing.T) {
	type record struct {
		Label   driver.Valuer `sql:"label,omitempty"`
		Limited driver.Valuer `sql:"limited,maxlen=3,omitempty"`
		Text    driver.Valuer `sql:"text,omitzero"`
	}

	var label *optionalInsertText
	var text *sqltype.Strings
	model := record{Label: label, Limited: label, Text: text}
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		t.Run(mode, func(t *testing.T) {
			b, err := lengthTestInsert(mode, model)
			if err != nil {
				t.Fatal(err)
			}

			want := `INSERT INTO "items" ("label", "limited", "text") VALUES (DEFAULT, $1, $2)`
			if mode == "Struct" {
				want = `INSERT INTO "items" ("limited", "text") VALUES ($1, $2)`
			}
			checkSQL(t, b, want, nil, text)

			b, err = lengthTestInsert(mode, model, "label")
			if err != nil {
				t.Fatal(err)
			}
			checkSQL(t, b, `INSERT INTO "items" ("label") VALUES ($1)`, label)
		})
	}
}

func TestInsertValuerLimitPlanRollbackAndProjection(t *testing.T) {
	type record struct {
		ID    int
		Value lengthTestValuer `sql:"value,maxlen=2"`
	}

	calls := 0
	plan, err := CompileInsertPlan[record]()
	if err != nil || calls != 0 {
		t.Fatal(err, calls)
	}

	b := Insert().Into("items").SetDialect(dialect.Postgres)
	good := record{1, lengthTestValuer{Result: "ok", Calls: &calls}}
	if err := plan.AppendTo(b, []record{good}); err != nil {
		t.Fatal(err)
	}

	bad := record{2, lengthTestValuer{Result: "long", Calls: &calls}}
	if err := plan.AppendTo(b, []record{good, bad}); err == nil {
		t.Fatal("accepted oversized encoded value")
	}
	checkSQL(t, b, `INSERT INTO "items" ("ID", "value") VALUES ($1, $2)`, 1, "ok")
	if err := plan.AppendTo(b, []record{good}); err != nil {
		t.Fatal(err)
	}
	checkSQL(t, b, `INSERT INTO "items" ("ID", "value") VALUES ($1, $2), ($3, $4)`, 1, "ok", 1, "ok")
	if calls != 4 {
		t.Fatal("rollback must not re-evaluate retained rows", calls)
	}
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		projected, err := lengthTestInsert(mode, bad, "ID")
		if err != nil || calls != 4 {
			t.Fatal("unselected Valuer was evaluated", err, calls)
		}
		checkSQL(t, projected, `INSERT INTO "items" ("ID") VALUES ($1)`, 2)
	}
}

func TestValuerLengthRulesPreserveUntaggedBehavior(t *testing.T) {
	type record struct{ Value lengthTestValuer }

	calls := 0
	model := record{lengthTestValuer{Result: []byte("unrestricted"), Calls: &calls}}
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		before := calls
		b, err := lengthTestInsert(mode, model)
		if err != nil {
			t.Fatal(err)
		}
		checkSQL(t, b, `INSERT INTO "items" ("Value") VALUES ($1)`, model.Value)
		if calls != before {
			t.Fatal("untagged Valuers must remain deferred", calls)
		}

		fixture := &scanFixture{}
		rows := b.SetDB(fixtureDB(t, fixture)).Returning("Value").QueryRowsContext(t.Context())
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if calls != before+1 || len(fixture.received) != 1 ||
			!reflect.DeepEqual(fixture.received[0].Value, model.Value.Result) {
			t.Fatal("untagged byte results must reach the driver unchanged", calls, fixture.received)
		}
	}
}
