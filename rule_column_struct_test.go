// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xgfone/go-sqlx/dialect"
	"github.com/xgfone/go-sqlx/sqltype"
)

func mustRuleColumnFromStruct[T any](t *testing.T, column string) RuleColumn {
	t.Helper()
	c, err := RuleColumnFromStruct[T](column)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRuleColumnFromStructMappingAndStrings(t *testing.T) {
	type child struct {
		Name *insertLimitedText `sql:"name,maxlen=6,lenunit=utf8bytes,overflow=truncate"`
	}
	type record struct {
		Title   string `sql:"title,omitempty,select=explicit,maxlen=2"`
		Profile *child `sql:"profile"`
	}

	title := mustRuleColumnFromStruct[**record](t, "title")
	profile := mustRuleColumnFromStruct[record](t, "profile_name")
	if title.Name() != "title" || title.Column() != Column("title") || profile.Name() != "profile_name" {
		t.Fatal(title, profile)
	}

	text := insertLimitedText("你😀a")
	pointer := &text
	b := Update().Table("items").Set(title.Set(""), profile.Set(&pointer)).
		Where(Eq("id", 7)).SetDialect(dialect.Postgres)
	text = "changed"
	checkSQL(t, b, `UPDATE "items" SET "title"=$1, "profile_name"=$2 WHERE ("id" = $3)`, "", "你", 7)
	checkSQL(t, Insert().Into("items").Row(title.InsertValue("你好")).SetDialect(dialect.Postgres),
		`INSERT INTO "items" ("title") VALUES ($1)`, "你好")

	var nilPointer *insertLimitedText
	value, err := profile.Apply(&nilPointer)
	if err != nil || value != nil {
		t.Fatal(value, err)
	}

	for _, input := range []any{
		"abc",
		[]string{"a"},
		Expr("UPPER(?)", "a"),
		Param(0),
		Value(Param(0)),
	} {
		if _, err := title.Apply(input); err == nil {
			t.Fatalf("accepted invalid input %T", input)
		}
	}

	var length *sqltype.StringLengthError
	if _, err := title.Apply("abc"); !errors.As(err, &length) ||
		length.Max != 2 || length.Actual != 3 {
		t.Fatal("lost tag length error", err)
	}
	checkSQL(t, Update().Table("items").Set(Set("title", "abc")).SetDialect(dialect.Postgres),
		`UPDATE "items" SET "title"=$1`, "abc")
}

func TestRuleColumnFromStructLiteralName(t *testing.T) {
	type record struct {
		Name string `sql:"literal.name,maxlen=3"`
	}

	name := mustRuleColumnFromStruct[record](t, "literal.name")
	literal := Column("literal.name").AsIdent().WithValueRule(sqltype.StringLimit{Max: 3})
	for _, rule := range []RuleColumn{name, literal} {
		if rule.Name() != "literal.name" || rule.Column() != literal.Column() {
			t.Fatal(rule)
		}

		checkSQL(t, SelectColumns(rule.Column()).SetDialect(dialect.Postgres), `SELECT "literal.name"`)
		checkSQL(t, Insert().Into("items").Row(rule.InsertValue("one")).SetDialect(dialect.Postgres),
			`INSERT INTO "items" ("literal.name") VALUES ($1)`, "one")
		checkSQL(t, Update().Table("items").Set(rule.Set("two")).SetDialect(dialect.Postgres),
			`UPDATE "items" SET "literal.name"=$1`, "two")
		if _, err := rule.Apply("long"); err == nil ||
			!strings.Contains(err.Error(), `column "literal.name"`) {
			t.Fatal(err)
		}
	}

	path := Column("literal.name").WithValueRule(sqltype.StringLimit{Max: 3})
	checkSQL(t, Update().Table("literal").Set(path.Set("two")).SetDialect(dialect.MySQL),
		"UPDATE `literal` SET `literal`.`name`=?", "two")
}

func TestRuleColumnFromStructLookupErrors(t *testing.T) {
	type record struct {
		Name    string `sql:"name,maxlen=2"`
		Other   string `sql:"other"`
		Hidden  string `sql:"-,maxlen=2"`
		private string `sql:"private,maxlen=2"`
	}

	for _, column := range []string{
		"",
		"Name",
		"items.name",
		"missing",
		"Hidden",
		"private",
		"other",
	} {
		_, err := RuleColumnFromStruct[record](column)
		if err == nil || !strings.Contains(err.Error(), column) {
			t.Fatal(column, err)
		}
	}

	type invalid struct {
		Name string `sql:"name,maxlen=-1"`
	}
	type truncateValuer struct {
		Value lengthTestValuer `sql:"value,maxlen=2,overflow=truncate"`
	}
	type duplicate struct {
		A string `sql:"value,maxlen=2"`
		B string `sql:"value,maxlen=2"`
	}
	type recursive struct{ Next *recursive }

	for _, get := range []func(string) (RuleColumn, error){
		RuleColumnFromStruct[int], RuleColumnFromStruct[any], RuleColumnFromStruct[time.Time],
		RuleColumnFromStruct[invalid], RuleColumnFromStruct[truncateValuer],
		RuleColumnFromStruct[duplicate], RuleColumnFromStruct[recursive],
	} {
		if _, err := get("value"); err == nil {
			t.Fatal("accepted invalid model metadata")
		}
	}

	// Creating rules and SELECT metadata must never evaluate a Valuer.
	type recordWithValuer struct {
		Value lengthTestValuer `sql:"value,maxlen=2"`
	}

	mustRuleColumnFromStruct[recordWithValuer](t, "value")
	checkSQL(t, Select().SelectType[recordWithValuer]().SetDialect(dialect.Postgres), `SELECT "value"`)
}

func TestRuleColumnFromStructValuerSnapshots(t *testing.T) {
	type record struct {
		Value lengthTestValuer `sql:"value,maxlen=7,lenunit=utf8bytes"`
	}

	calls := 0
	column := mustRuleColumnFromStruct[record](t, "value")
	v := lengthTestValuer{Result: "你😀", Calls: &calls}
	var length *sqltype.StringLengthError
	if _, err := column.Apply("你好😀"); !errors.As(err, &length) ||
		length.Unit != sqltype.UTF8Bytes || length.Actual != 10 || length.Max != 7 {
		t.Fatal("lost UTF-8 byte limit", err)
	}

	setter, cell := column.Set(sql.Named("v", Value(&v))), column.InsertValue(v)
	if calls != 2 {
		t.Fatal("encoding must happen at assignment", calls)
	}

	v.Result = "long after assignment"
	update := Update().Table("items").Set(setter).SetDialect(dialect.Postgres)
	insert := Insert().Into("items").Row(cell).SetDialect(dialect.Postgres)
	for range 2 {
		checkSQL(t, update, `UPDATE "items" SET "value"=$1`, "你😀")
		checkSQL(t, insert, `INSERT INTO "items" ("value") VALUES ($1)`, "你😀")
	}

	tmpl := mustCompileTemplate(t, update)
	if _, args, err := tmpl.Bind(); err != nil || !reflect.DeepEqual(args, []any{"你😀"}) {
		t.Fatal(args, err)
	}

	fixture := &scanFixture{}
	rows := update.SetDB(fixtureDB(t, fixture)).Returning("value").QueryRowsContext(context.Background())
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(fixture.received) != 1 || fixture.received[0].Value != "你😀" {
		t.Fatal("Build/Compile/execution re-encoded values", calls, fixture.received)
	}
}

func TestRuleColumnFromStructValuerPolicies(t *testing.T) {
	type record struct {
		Small sqltype.JSON[[]string] `sql:"small,maxlen=32"`
		Large sqltype.JSON[[]string] `sql:"large,maxlen=64"`
		Text  string                 `sql:"text,maxlen=2,overflow=truncate"`
	}

	small := mustRuleColumnFromStruct[record](t, "small")
	large := mustRuleColumnFromStruct[record](t, "large")
	value := sqltype.JSON[[]string]{V: []string{strings.Repeat("a", 40)}}
	if _, err := small.Apply(value); err == nil {
		t.Fatal("same Valuer type must respect each column's limit")
	}

	got, err := large.Apply(value)
	if err != nil || got != `["`+strings.Repeat("a", 40)+`"]` {
		t.Fatal(got, err)
	}

	calls := 0
	text := mustRuleColumnFromStruct[record](t, "text")
	valuer := lengthTestValuer{Result: "abcd", Calls: &calls}
	var dynamic any = &valuer
	type namedPointer *lengthTestValuer
	named := namedPointer(&valuer)
	for _, input := range []any{valuer, &valuer, &dynamic, named, &named} {
		_, err := text.Apply(input)
		if err == nil || calls != 0 || !strings.Contains(err.Error(), "overflow=reject") {
			t.Fatal("must reject truncation before invoking Valuer", err, calls)
		}
	}
	if got, err := text.Apply("abcd"); err != nil || got != "ab" {
		t.Fatal("existing string truncation changed", got, err)
	}

}

func TestRuleColumnFromStructPointersAndNull(t *testing.T) {
	type record struct {
		Value *lengthPointerText `sql:"value,maxlen=3,omitempty"`
	}

	column := mustRuleColumnFromStruct[record](t, "value")
	text := lengthPointerText("abc")
	pointer := &text
	for _, input := range []any{text, pointer, &pointer} {
		if got, err := column.Apply(input); err != nil || got != "ABC" {
			t.Fatal(got, err)
		}
	}

	var nilPointer *lengthPointerText
	for _, input := range []any{
		nil,
		nilPointer,
		&nilPointer,
		sql.NullString{},
		lengthTestValuer{},
	} {
		if got, err := column.Apply(input); err != nil || got != nil {
			t.Fatal(got, err)
		}
	}

	for _, tc := range []struct {
		input any
		want  string
	}{
		{sqltype.Strings(nil), ""}, {sqltype.JSONMap[int](nil), "{}"},
		{sqltype.JSON[[]string]{}, "[]"},
	} {
		if got, err := column.Apply(tc.input); err != nil || got != tc.want {
			t.Fatal("nil collections must retain encoding semantics", got, err)
		}
	}

	checkSQL(t, Update().Table("items").Set(column.Set(nilPointer)).SetDialect(dialect.Postgres),
		`UPDATE "items" SET "value"=$1`, nil)

	type cycle *cycle
	var recursive cycle
	recursive = &recursive
	if _, err := column.Apply(recursive); err == nil {
		t.Fatal("accepted recursive pointer input")
	}
}

func TestRuleColumnFromStructSharedRuleAndTemplate(t *testing.T) {
	type record struct {
		Value sqltype.JSON[[]string] `sql:"value,maxlen=32"`
	}

	column := mustRuleColumnFromStruct[record](t, "value")
	tmpl := mustCompileTemplate(t, Update().Table("items").
		Set(column.Column().Set(Param(0))).SetDialect(dialect.Postgres))

	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for range 10 {
				shared := mustRuleColumnFromStruct[*record](t, "value")
				value, err := shared.Apply(sqltype.JSON[[]string]{V: []string{"a"}})
				if err != nil {
					t.Error(err)
					return
				}

				_, args, err := tmpl.Bind(value)
				if err != nil || !reflect.DeepEqual(args, []any{`["a"]`}) {
					t.Error(args, err)
				}
			}
		})
	}
	workers.Wait()
}

func TestValuerLengthTagsDoNotTransformReads(t *testing.T) {
	type record struct {
		Value sqltype.JSON[[]string] `sql:"value,maxlen=1"`
	}

	var got record
	fixture := &scanFixture{values: []driver.Value{`["long"]`}}
	found, err := fixtureDB(t, fixture).Select().SelectType[record]().From("items").
		QueryRowContext(context.Background()).Bind(&got)
	if err != nil || !found || !reflect.DeepEqual(got.Value.V, []string{"long"}) {
		t.Fatal("length tags must not limit or encode reads", got, found, err)
	}
}

func TestStructRuleValueReceiverDynamicInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		column RuleColumn
	}{
		{"string_field", mustRuleColumnFromStruct[structRuleField[string]](t, "value")},
		{"valuer_field", mustRuleColumnFromStruct[structRuleField[lengthTestValuer]](t, "value")},
		{"pointer_field", mustRuleColumnFromStruct[structRuleField[*lengthTestValuer]](t, "value")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, kind := range []string{"value", "pointer"} {
				t.Run(kind, func(t *testing.T) {
					calls := 0
					value := lengthTestValuer{Result: "abc", Calls: &calls}
					var input any = value
					if kind == "pointer" {
						input = &value
					}

					update := Update().Table("items").Set(tc.column.Set(input))
					insert := Insert().Into("items").Row(tc.column.InsertValue(input))
					if calls != 2 {
						t.Fatal("each assignment must encode exactly once", calls)
					}

					value.Result = "changed after assignment"
					for _, b := range []templateBuilder{update, insert} {
						for range 2 {
							_, args, err := b.Build()
							if err != nil || !reflect.DeepEqual(args, []any{"abc"}) || calls != 2 {
								t.Fatal("dynamic Valuer snapshot changed", args, err, calls)
							}
						}
					}

					calls = 0
					_, err := tc.column.Apply(lengthTestValuer{Result: "abcd", Calls: &calls})
					if err == nil || calls != 1 {
						t.Fatal("encoded string bypassed the model limit", err, calls)
					}
				})
			}
		})
	}
}

func TestStructRuleStringPointerFastPathParity(t *testing.T) {
	type record struct {
		Reject *string `sql:"reject,maxlen=3"`
		Runes  *string `sql:"runes,maxlen=2,overflow=truncate"`
		Bytes  *string `sql:"bytes,maxlen=4,lenunit=utf8bytes,overflow=truncate"`
	}

	for _, tc := range []struct {
		name, column, text string
		want               any
		bad, null          bool
	}{
		{"empty", "reject", "", "", false, false},
		{"unicode", "reject", "你😀a", "你😀a", false, false},
		{"overflow", "reject", "abcd", nil, true, false},
		{"rune_truncation", "runes", "你😀a", "你😀", false, false},
		{"byte_truncation", "bytes", "你😀a", "你", false, false},
		{"invalid_utf8", "reject", "\xff", nil, true, false},
		{"invalid_utf8_truncate", "runes", "\xff", nil, true, false},
		{"null", "reject", "", nil, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			column := mustRuleColumnFromStruct[record](t, tc.column)
			for _, mode := range []string{"Struct", "Structs", "Plan", "Set", "InsertValue"} {
				t.Run(mode, func(t *testing.T) {
					text := tc.text
					input := &text
					if tc.null {
						input = nil
					}

					var b templateBuilder
					var err error
					switch mode {
					case "Set":
						b = Update().Table("items").Set(column.Set(input))
					case "InsertValue":
						b = Insert().Into("items").Row(column.InsertValue(input))
					default:
						b, err = lengthTestInsert(mode, &record{input, input, input}, tc.column)
					}
					if text != tc.text {
						t.Fatal("extraction changed the source string")
					}
					if err == nil {
						_, _, err = b.Build()
					}
					if (err != nil) != tc.bad {
						t.Fatal("different string-pointer validation", err)
					}
					if tc.bad {
						return
					}

					text = "changed after extraction"
					for range 2 {
						_, args, err := b.Build()
						if err != nil || !reflect.DeepEqual(args, []any{tc.want}) {
							t.Fatal("lost the string snapshot", args, err)
						}
					}

					tmpl := mustCompileTemplate(t, b)
					_, args, err := tmpl.Bind()
					if err != nil || !reflect.DeepEqual(args, []any{tc.want}) {
						t.Fatal(args, err)
					}
				})
			}
		})
	}
}

func ExampleRuleColumnFromStruct() {
	type User struct {
		Tags sqltype.JSON[[]string] `sql:"tags,maxlen=32"`
	}

	tags, err := RuleColumnFromStruct[User]("tags")
	if err != nil {
		panic(err)
	}

	query, args, err := Update().Table("users").
		Set(tags.Set(sqltype.JSON[[]string]{V: []string{"a", "b"}})).
		Where(Eq("id", 7)).SetDialect(dialect.Postgres).Build()
	if err != nil {
		panic(err)
	}

	fmt.Println(query)
	fmt.Println(args)
	// Output:
	// UPDATE "users" SET "tags"=$1 WHERE ("id" = $2)
	// [["a","b"] 7]
}
