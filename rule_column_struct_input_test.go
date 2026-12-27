// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"database/sql/driver"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/xgfone/go-sqlx/internal/rowbind"
	"github.com/xgfone/go-sqlx/sqltype"
)

type structRulePointerState struct {
	calls    int
	receiver *structRulePointerValue
}

type structRulePointerValue struct {
	Result driver.Value
	State  *structRulePointerState
	Err    error
}

func (v *structRulePointerValue) Value() (driver.Value, error) {
	v.State.calls++
	v.State.receiver = v
	return v.Result, v.Err
}

type structRulePointerRecord struct {
	Value structRulePointerValue `sql:"value,maxlen=3"`
}

type structRuleField[T any] struct {
	Value T `sql:"value,maxlen=3"`
}

func checkStructPointerPath[T any](t *testing.T, input T, state *structRulePointerState, source *structRulePointerValue, copyReceiver, null bool) {
	t.Helper()
	column := mustRuleColumnFromStruct[structRuleField[T]](t, "value")
	if state.calls != 0 {
		t.Fatal("metadata preparation invoked Value")
	}

	for _, mode := range []string{
		"Struct",
		"StructPointer",
		"Structs",
		"Plan",
		"Set",
		"InsertValue",
	} {
		t.Run(mode, func(t *testing.T) {
			source.Result = "abc"
			state.calls, state.receiver = 0, nil
			var b templateBuilder
			var err error
			switch mode {
			case "Set":
				b = Update().Table("items").Set(column.Set(input))
			case "InsertValue":
				b = Insert().Into("items").Row(column.InsertValue(input))
			case "StructPointer":
				b, err = lengthTestInsert("Struct", &structRuleField[T]{Value: input})
			default:
				b, err = lengthTestInsert(mode, structRuleField[T]{Value: input})
			}
			if err != nil {
				t.Fatal(err)
			}

			calls := 1
			var expected any = "abc"
			if null {
				calls, expected = 0, nil
			}
			if state.calls != calls {
				t.Fatal("pointer traversal changed Value call count", state.calls, calls)
			}
			if !null && ((state.receiver != source) != copyReceiver || state.receiver.State != state) {
				t.Fatal("wrong receiver identity", state.receiver, source, copyReceiver)
			}

			// A shared pointer can change after extraction too: only the encoded
			// argument is frozen, and subsequent rendering must not read it again.
			source.Result = "changed after extraction"
			if copyReceiver && !null && state.receiver.Result != "abc" {
				t.Fatal("receiver copy changed with the original value")
			}
			for range 2 {
				_, args, err := b.Build()
				if err != nil || !reflect.DeepEqual(args, []any{expected}) || state.calls != calls {
					t.Fatal("pointer source was read again", args, err, state.calls)
				}
			}

			tmpl := mustCompileTemplate(t, b)
			if _, args, err := tmpl.Bind(); err != nil || state.calls != calls ||
				!reflect.DeepEqual(args, []any{expected}) {
				t.Fatal(args, err, state.calls)
			}
		})
	}
}

func TestStructRulePointerValuerCopies(t *testing.T) {
	state := new(structRulePointerState)
	value := structRulePointerValue{Result: "abc", State: state}
	checkStructPointerPath(t, value, state, &value, true, false)

	// Addressable model fields must not be used as pointer-only receivers.
	// Keep the model alive so this compares against the actual source field,
	// rather than another value copy made while setting up the test.
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		t.Run(mode+"_addressable_field", func(t *testing.T) {
			state := new(structRulePointerState)
			model := structRulePointerRecord{structRulePointerValue{Result: "abc", State: state}}
			b, err := lengthTestInsert(mode, &model)
			if err != nil || state.calls != 1 ||
				state.receiver == &model.Value ||
				state.receiver.State != state {
				t.Fatal("addressable field was not shallow-copied", err, state)
			}

			model.Value.Result = "changed after extraction"
			_, args, err := b.Build()
			if err != nil || state.calls != 1 ||
				state.receiver.Result != "abc" ||
				!reflect.DeepEqual(args, []any{"abc"}) {
				t.Fatal("receiver or encoded snapshot still aliases the field", args, err, state)
			}
		})
	}
}

func TestStructRuleDeclaredCopyTypeFallback(t *testing.T) {
	column := mustRuleColumnFromStruct[structRulePointerRecord](t, "value")
	state := new(structRulePointerState)
	source := &structRulePointerValue{Result: "abc", State: state}
	deep := &source
	foreign := structRuleDynamicValue(*source)
	type namedPointer *structRulePointerValue
	for _, tc := range []struct {
		input any
		copy  bool
	}{
		{*source, true}, // Exact declared type takes the copy shortcut.
		{source, false},
		{&deep, false},
		{foreign, true}, // Different value type must discover its own *T method.
		{namedPointer(source), true},
		{*source, true}, // A preceding fallback must not change the shortcut.
	} {
		state.calls, state.receiver = 0, nil
		got, err := column.Apply(tc.input)
		if err != nil || got != "abc" || state.calls != 1 ||
			(state.receiver != source) != tc.copy {
			t.Fatalf("%T: got %v, %v, calls %d, copied %v; want copied %v",
				tc.input, got, err, state.calls, state.receiver != source, tc.copy)
		}
	}

	// The declared copy type does not restrict explicit rules to that Go type.
	var nilNumber *int
	for _, input := range []any{"abc", nilNumber, &nilNumber} {
		if _, err := column.Apply(input); err != nil {
			t.Fatal("declared copy type rejected a compatible runtime input", err)
		}
	}

	number := 123
	for _, input := range []any{number, &number} {
		if _, err := column.Apply(input); err == nil {
			t.Fatal("unsupported runtime type accepted")
		}
	}
}

func TestStructRuleAllocations(t *testing.T) {
	state := new(structRulePointerState)
	model := structRulePointerRecord{structRulePointerValue{Result: "abc", State: state}}
	column := mustRuleColumnFromStruct[structRulePointerRecord](t, "value")
	meta, err := rowbind.Describe(reflect.TypeFor[structRulePointerRecord]())
	if err != nil {
		t.Fatal(err)
	}

	var input any = model.Value
	field := meta.Field("value")
	v := reflect.ValueOf(&model).Elem().Field(0)
	type namedPointer *structRulePointerValue
	type namedChain *namedPointer
	p1 := namedPointer(&model.Value)
	p2 := namedChain(&p1)
	other := mustRuleColumnFromStruct[structRuleDynamicRecord](t, "value")
	var valuer driver.Valuer = &model.Value
	pointer := &model.Value
	text := "abc"
	for _, tc := range []struct {
		name string
		max  float64
		run  func()
	}{
		{"value_argument", 1, func() { _, err = column.Apply(input) }},
		{"addressable_field", 1, func() { _ = insertLimitedString(v, field) }},
		{"pointer_argument", 0, func() { _, err = column.Apply(&model.Value) }},
		{"named_pointer_chain", 1, func() { _, err = column.Apply(&p2) }},
		{"dynamic_value_argument", 1, func() { _, err = other.Apply(input) }},
		{"interface_pointer", 0, func() { _, err = other.Apply(&valuer) }},
		{"deep_pointer", 0, func() { _, err = other.Apply(&pointer) }},
		{"string_pointer", 1, func() { _, err = other.Apply(&text) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := testing.AllocsPerRun(100, tc.run); got > tc.max || err != nil {
				t.Fatalf("got %.0f allocations, want at most %.0f; error %v", got, tc.max, err)
			}
		})
	}
}

type structRuleDynamicValue structRulePointerValue

type structRuleDynamicRecord struct {
	Value string `sql:"value,maxlen=64"`
}

func (v *structRuleDynamicValue) Value() (driver.Value, error) {
	return (*structRulePointerValue)(v).Value()
}

func TestStructRuleDynamicInterfacePayloadChanges(t *testing.T) {
	column := mustRuleColumnFromStruct[structRuleDynamicRecord](t, "value")
	state := new(structRulePointerState)
	value := &structRulePointerValue{Result: "abc", State: state}
	var typedNil *structRulePointerValue
	var payload any
	// Reuse the same interface storage through ordinary and defined pointers.
	type namedAny *any
	type namedChain *namedAny
	named := namedAny(&payload)
	chain := namedChain(&named)
	inputs := []any{&payload, named, &named, chain, &chain}
	for _, tc := range []struct {
		payload any
		want    any
		bad     bool
		calls   int
	}{
		{nil, nil, false, 0},
		{typedNil, nil, false, 0},
		{value, "abc", false, 1},
		{"abc", nil, true, 0},
		{*value, nil, true, 0}, // A value T held in any does not itself implement Valuer.
		{sqltype.Strings(nil), "", false, 0},
		{sqltype.JSONMap[int](nil), "{}", false, 0},
		{value, "abc", false, 1},
		{nil, nil, false, 0},
	} {
		payload = tc.payload
		for _, input := range inputs {
			before := state.calls
			got, err := column.Apply(input)
			if (err != nil) != tc.bad || !tc.bad && got != tc.want || state.calls != before+tc.calls {
				t.Fatalf("input %T, payload %T: got %#v, %v, calls %d; want %#v, bad=%v, calls %d",
					input, payload, got, err, state.calls-before, tc.want, tc.bad, tc.calls)
			}
		}
	}

	// A rejected runtime payload must not change the reusable rule.
	if got, err := column.Apply("abc"); err != nil || got != "abc" {
		t.Fatal(got, err)
	}
}

type structRuleNilSlice []string

func (v *structRuleNilSlice) Value() (driver.Value, error) {
	if v == nil {
		panic("nil slice receiver must not be called")
	}
	return sqltype.EncodeJSON(*v)
}

type structRuleNilMap map[string]int

func (v *structRuleNilMap) Value() (driver.Value, error) {
	if v == nil {
		panic("nil map receiver must not be called")
	}
	return sqltype.EncodeJSON(*v)
}

func TestStructRulePointerOnlyNilCollectionsParity(t *testing.T) {
	type record struct {
		Slice    structRuleNilSlice   `sql:"slice,maxlen=2"`
		Map      structRuleNilMap     `sql:"map,maxlen=2"`
		SlicePtr *structRuleNilSlice  `sql:"slice_ptr,maxlen=2"`
		MapPtr   *structRuleNilMap    `sql:"map_ptr,maxlen=2"`
		Deep     **structRuleNilSlice `sql:"deep,maxlen=2"`
	}
	columns := []RuleColumn{
		mustRuleColumnFromStruct[record](t, "slice"),
		mustRuleColumnFromStruct[record](t, "map"),
		mustRuleColumnFromStruct[record](t, "slice_ptr"),
		mustRuleColumnFromStruct[record](t, "map_ptr"),
		mustRuleColumnFromStruct[record](t, "deep"),
	}
	for _, populatedPointers := range []bool{false, true} {
		for _, mode := range []string{"Struct", "Structs", "Plan", "Set", "InsertValue"} {
			t.Run(fmt.Sprintf("%v/%s", populatedPointers, mode), func(t *testing.T) {
				var model record
				want := []any{"[]", "{}", nil, nil, nil}
				if populatedPointers {
					model.SlicePtr, model.MapPtr = &model.Slice, &model.Map
					model.Deep = &model.SlicePtr
					want = []any{"[]", "{}", "[]", "{}", "[]"}
				} else {
					model.Deep = &model.SlicePtr // A nonnil **T with a nil *T leaf.
				}

				var b templateBuilder
				var err error
				switch mode {
				case "Set", "InsertValue":
					values := []any{model.Slice, model.Map, model.SlicePtr, model.MapPtr, model.Deep}
					if mode == "Set" {
						q := Update().Table("items")
						for i, c := range columns {
							q.Set(c.Set(values[i]))
						}
						b = q
					} else {
						cells := make([]ColumnValue, len(columns))
						for i, c := range columns {
							cells[i] = c.InsertValue(values[i])
						}
						b = Insert().Into("items").Row(cells...)
					}
				default:
					b, err = lengthTestInsert(mode, &model)
				}

				if err != nil {
					t.Fatal(err)
				}

				_, args, err := b.Build()
				if err != nil || !reflect.DeepEqual(args, want) || model.Slice != nil || model.Map != nil {
					t.Fatal("nil collections and nil receiver pointers lost distinct semantics", args, err)
				}
			})
		}
	}
}

func TestStructRuleConcurrentInputs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		column RuleColumn
	}{
		{"declared_type", mustRuleColumnFromStruct[structRulePointerRecord](t, "value")},
		{"dynamic_type", mustRuleColumnFromStruct[structRuleDynamicRecord](t, "value")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := make(chan struct{})
			var ready, workers sync.WaitGroup
			const count = 32
			ready.Add(count)
			for i := range count {
				workers.Go(func() {
					state := new(structRulePointerState)
					want := fmt.Sprintf("%02d", i)
					value := structRulePointerValue{Result: want, State: state}
					var input any = value
					ready.Done()
					<-start
					for range 10 {
						got, err := tc.column.Apply(input)
						if err != nil || got != want {
							t.Error("shared rules retained another input's result", got, err)
							return
						}
					}
					if state.calls != 10 || state.receiver == &value {
						t.Error("each input needs its own copy and one Value call", state)
					}
				})
			}
			ready.Wait()
			close(start)
			workers.Wait()
		})
	}
}
