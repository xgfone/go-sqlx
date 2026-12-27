// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"database/sql/driver"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/xgfone/go-sqlx/dialect"
	"github.com/xgfone/go-sqlx/sqltype"
)

func TestStructValuerLimitsSQLiteSplitAndTemplateExecution(t *testing.T) {
	db := openSQLiteTestDB(t)
	_, err := db.ExecContext(t.Context(), "CREATE TABLE model_values(id INTEGER PRIMARY KEY,value TEXT DEFAULT 'default')")
	if err != nil {
		t.Fatal(err)
	}

	type record struct {
		ID    int              `sql:"id"`
		Value lengthTestValuer `sql:"value,omitempty,maxlen=8"`
	}

	calls := 0
	input := []record{
		{1, lengthTestValuer{Result: "first", Calls: &calls}},
		{2, lengthTestValuer{Result: "must be omitted", Calls: &calls, Omit: true}},
		{3, lengthTestValuer{Result: "third", Calls: &calls}},
	}

	b := db.Insert().Into("model_values").Structs(input)
	if calls != 2 {
		t.Fatal("only included fields may be encoded", calls)
	}

	for i := range input {
		input[i].Value.Result = "modified after extraction"
	}

	for range 2 {
		if _, _, err := b.Build(); !errors.Is(err, ErrMultipleStatements) {
			t.Fatal(err)
		}
		if _, err := b.Compile(); !errors.Is(err, ErrMultipleStatements) {
			t.Fatal(err)
		}

		statements, err := b.BuildBatch()
		if err != nil || len(statements) != 3 ||
			!reflect.DeepEqual(statements[0].Args, []any{1, "first"}) ||
			!reflect.DeepEqual(statements[1].Args, []any{2}) ||
			!reflect.DeepEqual(statements[2].Args, []any{3, "third"}) || calls != 2 {
			t.Fatal("split planning must reuse encoded snapshots", statements, err, calls)
		}
	}

	if _, err := b.ExecContext(t.Context()); err != nil || calls != 2 {
		t.Fatal("split execution must not re-encode", err, calls)
	}

	read := func(want string) {
		t.Helper()
		var got string
		err := db.QueryRowContext(t.Context(), "SELECT group_concat(value, ',') FROM (SELECT value FROM model_values ORDER BY id)").Scan(&got)
		if err != nil || got != want {
			t.Fatal(got, err)
		}
	}
	read("first,default,third")

	column := mustRuleColumnFromStruct[record](t, "value")
	update := db.Update().Table("model_values").Where(Eq("id", 1)).
		Set(column.Set(lengthTestValuer{Result: "edited", Calls: &calls}))
	tmpl := mustCompileTemplate(t, update)
	for range 2 {
		if _, err := update.ExecContext(t.Context()); err != nil || calls != 3 {
			t.Fatal(err, calls)
		}
		if _, err := tmpl.ExecContext(t.Context(), db); err != nil || calls != 3 {
			t.Fatal("template constants must not re-encode", err, calls)
		}
	}
	read("edited,default,third")

	slots := mustCompileTemplate(t, db.Update().Table("model_values").
		Set(column.Column().Set(Param(0))).Where(Eq("id", 1)))
	checked, err := column.Apply(lengthTestValuer{Result: "slot", Calls: &calls})
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		_, err := slots.ExecContext(t.Context(), db, checked)
		if err != nil || calls != 4 {
			t.Fatal("checked template inputs must not re-encode", err, calls)
		}
	}
	read("slot,default,third")

	bad := lengthTestValuer{Result: "too long for this field", Calls: &calls}
	_, err = db.Insert().Into("model_values").Struct(record{4, bad}).ExecContext(t.Context())
	if err == nil {
		t.Fatal("oversized INSERT reached the database")
	}

	err = NewOper[record]("model_values").WithDB(db).Update(t.Context(), column.Set(bad), Eq("id", 1))
	if err == nil || calls != 6 {
		t.Fatal("oversized UPDATE reached the database or re-encoded", err, calls)
	}
	read("slot,default,third")
}

func TestStructValuerLimitsKeepV1DeferredAssignments(t *testing.T) {
	db := openSQLiteTestDB(t)
	_, err := db.ExecContext(t.Context(), "CREATE TABLE model_values(id INTEGER PRIMARY KEY,value TEXT)")
	if err != nil {
		t.Fatal(err)
	}

	_, err = db.ExecContext(t.Context(), "INSERT INTO model_values(id,value) VALUES (1,'initial')")
	if err != nil {
		t.Fatal(err)
	}

	type record struct {
		Value lengthTestValuer `sql:"value,maxlen=1"`
	}

	calls := 0
	v := lengthTestValuer{Result: strings.Repeat("x", 64), Calls: &calls}
	for _, makeSetter := range []func() Updater{
		func() Updater { return Set("value", v) },
		func() Updater { return NewTypedColumn[driver.Valuer]("value").Set(v) },
		func() Updater {
			return Column("value").WithValueRule(ValueRuleFunc(func(input any) (any, error) {
				if !reflect.DeepEqual(input, v) {
					t.Fatal("custom rules must receive the original Valuer", input)
				}
				return input, nil
			})).Set(v)
		},
	} {
		before := calls
		setter := makeSetter()
		b := db.Update().Table("model_values").Set(setter).Where(Eq("id", 1))
		if _, _, err := b.Build(); err != nil || calls != before {
			t.Fatal(err, calls)
		}

		tmpl := mustCompileTemplate(t, b)
		if _, _, err := tmpl.Bind(); err != nil || calls != before {
			t.Fatal("existing assignments must stay deferred through binding", err, calls)
		}
		if _, err := b.ExecContext(t.Context()); err != nil || calls != before+1 {
			t.Fatal(err, calls)
		}
		if _, err := tmpl.ExecContext(t.Context(), db); err != nil || calls != before+2 {
			t.Fatal("existing Valuers must run on every execution", err, calls)
		}

		err := NewOper[record]("model_values").WithDB(db).Update(t.Context(), setter, Eq("id", 1))
		if err != nil || calls != before+3 {
			t.Fatal("Oper.Update must not implicitly adopt model tags", err, calls)
		}
	}

	before := calls
	_, err = Column("value").WithValueRule(sqltype.StringLimit{Max: 1}).Apply(v)
	if err == nil || calls != before {
		t.Fatal("StringLimit must not gain implicit Valuer conversion", err, calls)
	}

	// Untagged struct fields also retain execution-time Valuer behavior.
	type untagged struct {
		Value lengthTestValuer `sql:"value"`
	}

	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		before := calls
		b, err := lengthTestInsert(mode, untagged{v})
		if err != nil {
			t.Fatal(err)
		}

		b.Into("model_values").SetDB(db).SetDialect(dialect.SQLite)
		tmpl := mustCompileTemplate(t, b)
		if _, _, err := b.Build(); err != nil || calls != before {
			t.Fatal(err, calls)
		}

		_, err = tmpl.ExecContext(t.Context(), db)
		if err != nil || calls != before+1 {
			t.Fatal("untagged struct fields must stay deferred", err, calls)
		}
	}
}

type structRuleWriteRecord[T any] struct {
	Value T `sql:"value,maxlen=4"`
}
type structRuleWriteInput[T any] struct {
	value      T
	calls      func() int
	change     func()
	receiverOK func() bool
}

// Apply the same contract to value receivers, copied values and pointer/interface
// fallback paths. Receiver identity is checked separately from the encoded result.
func testStructValuerWrites[T any](t *testing.T, makeInput func(driver.Value, error) structRuleWriteInput[T]) {
	t.Helper()
	column := mustRuleColumnFromStruct[structRuleWriteRecord[T]](t, "value")
	encodingErr := errors.New("encoding failed")
	for _, tc := range []struct {
		name   string
		result driver.Value
		err    error
		text   string
	}{
		{"empty", "", nil, ""},
		{"null", nil, nil, ""},
		{"runes", "你😀ab", nil, ""},
		{"length", "你😀abc", nil, "exceeds maximum 4"},
		{"invalid_utf8", "\xff", nil, "valid UTF-8"},
		{"bytes", []byte("abc"), nil, "return string or nil"},
		{"number", int64(1), nil, "return string or nil"},
		{"bool", true, nil, "return string or nil"},
		{"defined_string", insertLimitedText("a"), nil, "return string or nil"},
		{"valuer_error", nil, encodingErr, "encoding failed"},
	} {
		for _, mode := range []string{"Struct", "StructPointer", "Structs", "Plan", "Set", "InsertValue"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				input := makeInput(tc.result, tc.err)
				model := structRuleWriteRecord[T]{Value: input.value}
				var b templateBuilder
				var err error
				switch mode {
				case "Set":
					b = Update().Table("items").Set(column.Set(input.value))
				case "InsertValue":
					b = Insert().Into("items").Row(column.InsertValue(input.value))
				case "StructPointer":
					b, err = lengthTestInsert("Struct", &model)
				default:
					b, err = lengthTestInsert(mode, model)
				}
				if input.calls() != 1 || (input.receiverOK != nil && !input.receiverOK()) {
					t.Fatal("wrong Value call count or receiver identity", input.calls())
				}

				// An AppendTo failure leaves the builder unchanged; other paths
				// retain their error for Build/Compile without encoding again.
				appendFailed := err != nil
				if err == nil {
					_, _, err = b.Build()
				}
				if (err != nil) != (tc.text != "") {
					t.Fatal(err)
				}
				if err != nil && (!strings.Contains(err.Error(), `column "value"`) ||
					!strings.Contains(err.Error(), tc.text)) {
					t.Fatal("lost column context or validation error", err)
				}
				if tc.err != nil && !errors.Is(err, tc.err) {
					t.Fatal("lost Value error", err)
				}
				if tc.name == "length" {
					var length *sqltype.StringLengthError
					if !errors.As(err, &length) || length.Max != 4 ||
						length.Actual != 5 || length.Unit != sqltype.Runes {
						t.Fatal("lost encoded length error", err)
					}
				}

				input.change()
				if !appendFailed {
					for range 2 {
						_, args, again := b.Build()
						if (again != nil) != (tc.text != "") ||
							(again == nil && !reflect.DeepEqual(args, []any{tc.result})) {
							t.Fatal("build lost the encoded snapshot/error", args, again)
						}
					}

					tmpl, compileErr := b.Compile()
					if (compileErr != nil) != (tc.text != "") {
						t.Fatal(compileErr)
					}
					if compileErr == nil {
						if _, args, err := tmpl.Bind(); err != nil ||
							!reflect.DeepEqual(args, []any{tc.result}) {
							t.Fatal(args, err)
						}
					}
				}
				if input.calls() != 1 {
					t.Fatal("rendering repeated Value", input.calls())
				}
			})
		}
	}
}

func TestStructValuerWritePaths(t *testing.T) {
	t.Run("value_receiver", func(t *testing.T) {
		testStructValuerWrites(t, func(result driver.Value, err error) structRuleWriteInput[lengthTestValuer] {
			calls := 0
			value := lengthTestValuer{Result: result, Err: err, Calls: &calls}
			return structRuleWriteInput[lengthTestValuer]{
				value:  value,
				calls:  func() int { return calls },
				change: func() { value.Result = "changed" },
			}
		})
	})
	t.Run("pointer_only_value", func(t *testing.T) {
		testStructValuerWrites(t, func(result driver.Value, err error) structRuleWriteInput[structRulePointerValue] {
			state := new(structRulePointerState)
			value := structRulePointerValue{Result: result, Err: err, State: state}
			return structRuleWriteInput[structRulePointerValue]{
				value:  value,
				calls:  func() int { return state.calls },
				change: func() { value.Result = "changed" },
				receiverOK: func() bool {
					return state.receiver != nil && state.receiver != &value
				},
			}
		})
	})
	t.Run("pointer_chain", func(t *testing.T) {
		testStructValuerWrites(t, func(result driver.Value, err error) structRuleWriteInput[***structRulePointerValue] {
			state := new(structRulePointerState)
			value := &structRulePointerValue{Result: result, Err: err, State: state}
			pointer := &value
			return structRuleWriteInput[***structRulePointerValue]{
				value:      &pointer,
				calls:      func() int { return state.calls },
				change:     func() { value.Result = "changed" },
				receiverOK: func() bool { return state.receiver == value },
			}
		})
	})
	t.Run("named_interface", func(t *testing.T) {
		type namedPointer *driver.Valuer
		type namedChain *namedPointer
		testStructValuerWrites(t, func(result driver.Value, err error) structRuleWriteInput[*namedChain] {
			calls := 0
			var value driver.Valuer = lengthTestValuer{
				Result: result,
				Calls:  &calls,
				Err:    err,
			}
			named := namedPointer(&value)
			chain := namedChain(&named)
			return structRuleWriteInput[*namedChain]{
				value:  &chain,
				calls:  func() int { return calls },
				change: func() { value = nil },
			}
		})
	})
}
