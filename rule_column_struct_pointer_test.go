// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"database/sql/driver"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestStructRuleMultilevelPointerPaths(t *testing.T) {
	for _, depth := range []int{1, 2, 3, 5} {
		t.Run(string(rune('0'+depth)), func(t *testing.T) {
			state := new(structRulePointerState)
			source := &structRulePointerValue{Result: "abc", State: state}
			p1 := source
			p2 := &p1
			p3 := &p2
			p4 := &p3
			p5 := &p4
			switch depth {
			case 1:
				checkStructPointerPath(t, p1, state, source, false, false)
			case 2:
				checkStructPointerPath(t, p2, state, source, false, false)
			case 3:
				checkStructPointerPath(t, p3, state, source, false, false)
			case 5:
				checkStructPointerPath(t, p5, state, source, false, false)
			}
		})
	}
}

func TestStructRuleMultilevelNullPaths(t *testing.T) {
	for _, nilLevel := range []int{1, 2, 3} {
		t.Run(string(rune('0'+nilLevel)), func(t *testing.T) {
			state := new(structRulePointerState)
			source := &structRulePointerValue{Result: "abc", State: state}
			p1 := source
			p2 := &p1
			p3 := &p2
			switch nilLevel {
			case 1:
				p1 = nil
			case 2:
				p2 = nil
			case 3:
				p3 = nil
			}
			checkStructPointerPath(t, p3, state, source, false, true)
		})
	}
}

func TestStructRuleAmbiguousPromotedValuers(t *testing.T) {
	type ambiguous struct {
		lengthTestValuer
		structRulePointerValue
	}
	type namedPointer *ambiguous
	calls := 0
	state := new(structRulePointerState)
	value := ambiguous{
		lengthTestValuer:       lengthTestValuer{Result: "abc", Calls: &calls},
		structRulePointerValue: structRulePointerValue{Result: "abc", State: state},
	}
	pointer := &value
	named := namedPointer(pointer)
	column := mustRuleColumnFromStruct[structRuleDynamicRecord](t, "value")
	for _, input := range []any{value, pointer, &pointer, named, &named} {
		if _, err := column.Apply(input); err == nil || calls != 0 || state.calls != 0 {
			t.Fatalf("ambiguous methods must not select an embedded Valuer: %T, %v", input, err)
		}
	}
}

func TestStructRulePromotedPointerValuerCopies(t *testing.T) {
	type embeddedValue struct{ structRulePointerValue }
	type embeddedPointer struct{ *structRulePointerValue }
	type namedValuePointer *embeddedValue
	type namedSharedPointer *embeddedPointer

	t.Run("embedded_value", func(t *testing.T) {
		state := new(structRulePointerState)
		value := embeddedValue{structRulePointerValue{Result: "abc", State: state}}
		checkStructPointerPath(t, value, state, &value.structRulePointerValue, true, false)
	})
	t.Run("pointer_to_embedded_value", func(t *testing.T) {
		state := new(structRulePointerState)
		value := &embeddedValue{structRulePointerValue{Result: "abc", State: state}}
		checkStructPointerPath(t, value, state, &value.structRulePointerValue, false, false)
	})
	t.Run("named_pointer_to_embedded_value", func(t *testing.T) {
		state := new(structRulePointerState)
		value := &embeddedValue{structRulePointerValue{Result: "abc", State: state}}
		named := namedValuePointer(value)
		checkStructPointerPath(t, &named, state, &value.structRulePointerValue, true, false)
	})
	t.Run("embedded_pointer", func(t *testing.T) {
		state := new(structRulePointerState)
		source := &structRulePointerValue{Result: "abc", State: state}
		checkStructPointerPath(t, embeddedPointer{source}, state, source, false, false)
	})
	t.Run("named_pointer_to_embedded_pointer", func(t *testing.T) {
		state := new(structRulePointerState)
		source := &structRulePointerValue{Result: "abc", State: state}
		value := embeddedPointer{source}
		named := namedSharedPointer(&value)
		checkStructPointerPath(t, &named, state, source, false, false)
	})
}

var structRuleEmbeddedNilCalls atomic.Int32

type structRuleEmbeddedNilValuer struct{}

func (*structRuleEmbeddedNilValuer) Value() (driver.Value, error) {
	structRuleEmbeddedNilCalls.Add(1)
	return "nil", nil // A nil embedded receiver can have its own encoding.
}

func TestStructRuleEmbeddedNilValuer(t *testing.T) {
	type promoted struct{ *structRuleEmbeddedNilValuer }
	type namedPointer *promoted
	type record struct {
		Value namedPointer `sql:"value,maxlen=3"`
	}

	column := mustRuleColumnFromStruct[record](t, "value")
	for _, mode := range []string{"Struct", "Structs", "Plan", "Set", "InsertValue"} {
		t.Run(mode, func(t *testing.T) {
			structRuleEmbeddedNilCalls.Store(0)
			value := promoted{}
			input := namedPointer(&value)
			var b templateBuilder
			var err error
			switch mode {
			case "Set":
				b = Update().Table("items").Set(column.Set(input))
			case "InsertValue":
				b = Insert().Into("items").Row(column.InsertValue(input))
			default:
				b, err = lengthTestInsert(mode, &record{input})
			}
			if err != nil || structRuleEmbeddedNilCalls.Load() != 1 {
				t.Fatal("a nonnil outer Valuer must be called once", err, structRuleEmbeddedNilCalls.Load())
			}
			for range 2 {
				_, args, err := b.Build()
				if err != nil ||
					!reflect.DeepEqual(args, []any{"nil"}) ||
					structRuleEmbeddedNilCalls.Load() != 1 {
					t.Fatal("nil embedded receiver was confused with SQL NULL", args, err)
				}
			}

			tmpl := mustCompileTemplate(t, b)
			if _, args, err := tmpl.Bind(); err != nil ||
				!reflect.DeepEqual(args, []any{"nil"}) ||
				structRuleEmbeddedNilCalls.Load() != 1 {
				t.Fatal(args, err, structRuleEmbeddedNilCalls.Load())
			}
		})
	}

	structRuleEmbeddedNilCalls.Store(0)
	got, err := column.Apply((*structRuleEmbeddedNilValuer)(nil))
	if err != nil || got != nil || structRuleEmbeddedNilCalls.Load() != 0 {
		t.Fatal("a nil outer Valuer pointer must bind NULL without encoding", got, err)
	}
}

func TestStructRuleInterfaceCyclesRemainUnsupported(t *testing.T) {
	column := mustRuleColumnFromStruct[structRuleDynamicRecord](t, "value")
	type namedPointer *any
	var payload any
	named := namedPointer(&payload)
	for _, input := range []any{&payload, named, &named} {
		payload = input
		if _, err := column.Apply(input); err == nil {
			t.Fatalf("followed unsupported cyclic interface input %T", input)
		}
		if _, _, err := Update().Table("items").Set(column.Set(input)).Build(); err == nil {
			t.Fatalf("UPDATE accepted cyclic interface input %T", input)
		}
		if _, _, err := Insert().Into("items").Row(column.InsertValue(input)).Build(); err == nil {
			t.Fatalf("INSERT accepted cyclic interface input %T", input)
		}
	}

	payload = nil
	if got, err := column.Apply(named); err != nil || got != nil {
		t.Fatal("nil interface must still bind NULL", got, err)
	}
}

type structRuleIndirectCycle **structRuleIndirectCycle

func TestStructRuleIndirectPointerCycleFallback(t *testing.T) {
	var value structRuleIndirectCycle
	pointer := &value
	value = &pointer
	column := mustRuleColumnFromStruct[structRuleDynamicRecord](t, "value")
	for _, null := range []bool{false, true} {
		if null {
			pointer = nil
		}

		var input any = value
		for range 12 {
			got, err := column.Apply(input)
			if null {
				if err != nil || got != nil {
					t.Fatal("nil must precede indirect-cycle rejection", got, err)
				}
			} else if err == nil {
				t.Fatalf("accepted indirect pointer cycle %T", input)
			}

			// Add ordinary pointer prefixes without changing the cycle entry.
			prefix := reflect.New(reflect.TypeOf(input))
			prefix.Elem().Set(reflect.ValueOf(input))
			input = prefix.Interface()
		}
	}
}

type structRuleCycleFirst *structRuleCycleSecond

type structRuleCycleSecond *structRuleCycleFirst

func TestStructRuleMixedPointerCycleFallback(t *testing.T) {
	var a structRuleCycleFirst
	var b structRuleCycleSecond
	a, b = &b, &a

	column := mustRuleColumnFromStruct[structRuleDynamicRecord](t, "value")
	for _, input := range []any{a, &a, b, &b} {
		if _, err := column.Apply(input); err == nil {
			t.Fatalf("accepted recursive input %T", input)
		}
	}

	b = nil
	for _, input := range []any{a, &a, b, &b} {
		if got, err := column.Apply(input); err != nil || got != nil {
			t.Fatal("nil must be checked before rejecting pointer recursion", got, err)
		}
	}
}

func TestStructRuleNamedPointerCopies(t *testing.T) {
	type namedPointer *structRulePointerValue
	type namedChain *namedPointer
	for _, kind := range []string{"single", "chain", "null"} {
		t.Run(kind, func(t *testing.T) {
			state := new(structRulePointerState)
			source := &structRulePointerValue{Result: "abc", State: state}
			named := namedPointer(source)
			if kind == "single" {
				checkStructPointerPath(t, named, state, source, true, false)
			} else {
				if kind == "null" {
					named = nil
				}
				chain := namedChain(&named)
				checkStructPointerPath(t, &chain, state, source, true, kind == "null")
			}
		})
	}
}

func TestStructRuleValuerInterfacePaths(t *testing.T) {
	type namedPointer *driver.Valuer
	type namedChain *namedPointer
	for _, path := range []string{"ordinary", "named"} {
		for _, kind := range []string{"value", "nil_interface", "typed_nil", "nil_pointer"} {
			t.Run(path+"/"+kind, func(t *testing.T) {
				state := new(structRulePointerState)
				source := &structRulePointerValue{Result: "abc", State: state}
				var value driver.Valuer = source
				if kind == "nil_interface" {
					value = nil
				}
				if kind == "typed_nil" {
					value = (*structRulePointerValue)(nil)
				}
				if path == "named" {
					pointer := namedPointer(&value)
					if kind == "nil_pointer" {
						pointer = nil
					}
					chain := namedChain(&pointer)
					checkStructPointerPath(t, &chain, state, source, false, kind != "value")
				} else {
					pointer := &value
					if kind == "nil_pointer" {
						pointer = nil
					}
					chain := &pointer
					checkStructPointerPath(t, &chain, state, source, false, kind != "value")
				}
			})
		}
	}
}
