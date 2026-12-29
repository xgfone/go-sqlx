// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"database/sql/driver"
	"fmt"
	"reflect"

	"github.com/xgfone/go-sqlx/internal/rowbind"
	"github.com/xgfone/go-sqlx/sqltype"
)

// RuleColumnFromStruct returns a column with the maxlen, overflow and lenunit
// rules declared by a mapped field of T. T must be a struct or pointer chain
// to one. column is the SQL mapping name, including any flattened nested prefix,
// not the Go field name or a table-qualified path. Unknown columns, fields
// without maxlen and invalid model metadata return errors. Compilation reads
// no values and calls neither IsZero nor driver.Valuer.Value. The mapped name
// is one identifier, including any dots. [RuleColumn.Column] preserves that
// boundary for queries and assignments.
//
// The returned rule accepts strings, defined strings, driver.Valuer values and
// pointer chains to them, without checking Go assignability to the field type.
// Supported non-nil Valuers are called once per Apply, Set or InsertValue and
// must return string or nil. Valuers require overflow=reject; other policies
// fail before Value is called. Nil pointers bind NULL; nil slices/maps
// implementing Valuer retain their encoding semantics. Pointer-only Valuers
// on value arguments run on an addressable shallow copy. Successful values
// are snapshots; Build and execution do not call Value again. Callers' Value
// methods must not mutate shared input or panic.
//
// The result can be shared concurrently with safe input values. Omission and
// select tags are not assignment rules: zero values and nil remain explicit
// assignments. Ordinary Set, Oper.Update and WithValueRule keep their existing
// behavior; use the returned RuleColumn explicitly to apply model constraints.
func RuleColumnFromStruct[T any](column string) (RuleColumn, error) {
	if Column(column).hasIdentMarker() {
		return RuleColumn{}, fmt.Errorf("sqlx: model column %q must contain no NUL", column)
	}

	meta, err := rowbind.Describe(reflect.TypeFor[T]())
	if err != nil {
		return RuleColumn{}, err
	}

	field := meta.Field(column)
	if field == nil {
		return RuleColumn{}, fmt.Errorf("sqlx: unknown model column %q", column)
	}

	if field.StringLimit == nil {
		return RuleColumn{}, fmt.Errorf("sqlx: model column %q has no maxlen rule", column)
	}

	var copyType reflect.Type
	if field.LimitCopyValuer {
		copyType = field.Type
	}

	return Column(column).AsIdent().WithValueRule(structStringLimitRule{
		limit:    *field.StringLimit,
		copyType: copyType,
	}), nil
}

// Keep driver conversion local to model length rules. In particular, neither
// sqltype.StringLimit nor arbitrary rules gain implicit Valuer evaluation.
type structStringLimitRule struct {
	limit sqltype.StringLimit
	// copyType is only the declared value field's pointer-only Valuer type.
	// Other runtime types use the shared reader without caching per-type state.
	copyType reflect.Type
}

func (r structStringLimitRule) Apply(value any) (any, error) {
	if value == nil {
		return nil, nil
	}

	switch v := value.(type) {
	case string:
		s, err := r.limit.ApplyString(v)
		if err != nil {
			return nil, err
		}
		if len(s) == len(v) {
			return value, nil
		}
		return s, nil

	case driver.Valuer:
		if isNil(v) {
			return nil, nil
		}
		return r.applyValuer(v)
	}

	return r.applyNonValuer(value)
}

// Keep less common input handling out of the direct string/Valuer entry path.
func (r structStringLimitRule) applyNonValuer(value any) (any, error) {
	if v, ok := value.(*string); ok {
		if v == nil {
			return nil, nil
		}

		s, err := r.limit.ApplyString(*v)
		if err != nil {
			return nil, err
		}

		return s, nil
	}

	v := reflect.ValueOf(value)
	if r.copyType != nil && v.Type() == r.copyType {
		return r.copyValuer(v)
	}
	return r.applyFallback(v)
}

func (r structStringLimitRule) applyReflect(v reflect.Value) (any, error) {
	if !v.IsValid() {
		return nil, nil
	}

	kind := v.Kind()
	if (kind == reflect.Pointer || kind == reflect.Interface) && v.IsNil() {
		return nil, nil
	}

	// A pointer's nil state was checked above. Only an interface can still
	// contain a typed nil Valuer pointer.
	if valuer, ok := reflect.TypeAssert[driver.Valuer](v); ok {
		if kind == reflect.Interface && isNil(valuer) {
			return nil, nil
		}
		return r.applyValuer(valuer)
	}

	return r.applyFallback(v)
}

// applyFallback receives a valid value already known not to implement Valuer.
// Both public Apply and the field reader reuse their initial interface check.
func (r structStringLimitRule) applyFallback(v reflect.Value) (any, error) {
	depth := 0
	root := v.Type()
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil, nil
		}

		t := v.Type()
		named := t.Name() != ""
		if named {
			// Only defined pointers can form pointer-type cycles. Walk the
			// already visited type prefix on this uncommon path, retaining
			// neither a per-input collection nor an arbitrary depth limit.
			previous := root
			for range depth {
				if previous == t {
					return nil, fmt.Errorf("recursive pointer type %v", t)
				}
				previous = previous.Elem()
			}
		}

		depth++
		v = v.Elem()
		kind := v.Kind()
		if (kind == reflect.Pointer || kind == reflect.Interface) && v.IsNil() {
			return nil, nil
		}

		// Reuse a failed check only for a concrete, non-pointer, non-interface
		// T reached through an unnamed *T: T's methods also belong to *T.
		// Defined pointers inherit no methods. A further pointer or interface
		// may expose a different Valuer, so each requires a fresh check.
		if kind == reflect.Pointer || kind == reflect.Interface || named {
			if valuer, ok := reflect.TypeAssert[driver.Valuer](v); ok {
				if kind == reflect.Interface && isNil(valuer) {
					return nil, nil
				}
				return r.applyValuer(valuer)
			}
		}
	}

	t := v.Type()
	if reflect.PointerTo(t).Implements(_valuertype) {
		return r.copyValuer(v)
	}
	if v.Kind() != reflect.String {
		return nil, fmt.Errorf("maxlen requires a string or driver.Valuer, got %v", t)
	}
	return applyStructStringLimit(v, r.limit)
}

func (r structStringLimitRule) copyValuer(v reflect.Value) (any, error) {
	copy := reflect.New(v.Type())
	copy.Elem().Set(v)
	return r.applyValuer(copy.Interface().(driver.Valuer))
}

func applyStructStringLimit(v reflect.Value, limit sqltype.StringLimit) (any, error) {
	if v.Type() == columnType {
		if prefix, name, ok := splitColumnIdent(v.String()); ok {
			v = reflect.ValueOf(Column(prefix + name))
		}
	}

	s, err := limit.ApplyString(v.String())
	if err != nil {
		return nil, err
	}

	if len(s) == v.Len() {
		// Preserve existing struct-insertion behavior for defined string types.
		return v.Interface(), nil
	}

	return s, nil
}

func (r structStringLimitRule) applyValuer(v driver.Valuer) (any, error) {
	if r.limit.Overflow != sqltype.Reject {
		return nil, fmt.Errorf("driver.Valuer length limits require overflow=reject")
	}

	value, err := v.Value()
	if err != nil {
		return nil, fmt.Errorf("driver.Valuer.Value: %w", err)
	} else if value == nil {
		return nil, nil
	}

	s, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("maxlen requires driver.Valuer to return string or nil, got %T", value)
	} else if _, err := r.limit.ApplyString(s); err != nil {
		return nil, err
	}

	// Reject-only limits never transform the string. Keep Value's existing
	// interface rather than allocating another boxed string header.
	return value, nil
}
