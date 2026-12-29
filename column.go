// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"reflect"
	"strings"
)

// Column is a dot-separated column path, such as "id" or "u.id". It can be
// declared as a constant and used directly as a predicate's left operand.
// On the right, use [Column.Ref] explicitly to reference a column instead
// of binding its name as data. [Column] does not validate model or database
// metadata. Use [Column.AsIdent] for a literal name containing dots or a
// literal "*". Use [Column.String] for display. A direct string conversion
// can expose an internal NUL marker. Pass the Column itself to preserve
// identifier boundaries.
type Column string

var columnType = reflect.TypeFor[Column]()

// NUL is reserved at a path component boundary. The remainder is one name,
// even after Qualify prepends a path to the marked column.
const columnIdentPrefix = "\x00"

// A lone NUL cannot be decoded as a marker. Keep invalid raw names invalid
// until the builder reports the identifier error, even after qualification.
const invalidColumn Column = columnIdentPrefix

// AsIdent treats the entire column name as one identifier. Call Qualify
// afterwards to add a table or alias. Repeated calls leave the result unchanged.
func (c Column) AsIdent() Column {
	s := string(c)
	if strings.HasPrefix(s, columnIdentPrefix) || !needsIdentPrefix(s) {
		return c
	}
	return Column(columnIdentPrefix + c.String())
}

// String returns the unquoted display name, including any qualifiers.
// The result does not distinguish literal dots from path separators.
func (c Column) String() string {
	if prefix, name, ok := splitColumnIdent(string(c)); ok {
		return prefix + name
	}
	return string(c)
}

func splitColumnIdent(s string) (prefix, name string, ok bool) {
	i := strings.IndexByte(s, columnIdentPrefix[0])
	if i < 0 {
		return "", "", false
	}
	prefix, name = s[:i], s[i+1:]
	return prefix, name, (prefix == "" || strings.HasSuffix(prefix, ".")) && needsIdentPrefix(name)
}

// Only recognize markers that AsIdent emits. Other NULs must reach identifier validation.
func needsIdentPrefix(name string) bool {
	return name == "*" || strings.Contains(name, ".")
}

func (c Column) hasIdentMarker() bool {
	return strings.IndexByte(string(c), columnIdentPrefix[0]) >= 0
}

// Name returns the same unquoted name as [Column.String].
func (c Column) Name() string { return c.String() }

// Column returns c itself, matching [RuleColumn.Column].
func (c Column) Column() Column { return c }

// Typed declares T as the Go data type for this column without changing c or
// checking database metadata. Use [TypedColumn.Column] to return to untyped APIs.
func (c Column) Typed[T any]() TypedColumn[T] { return NewTypedColumn[T](c) }

// Qualify prefixes the path with a table, alias, or other qualifying path.
// An empty qualifier leaves c unchanged. Repeated calls prepend further qualifiers;
// they do not replace existing ones or declare aliases in FROM or JOIN.
func (c Column) Qualify(qualifier string) Column {
	if qualifier == "" {
		return c
	}
	if Column(qualifier).hasIdentMarker() {
		return invalidColumn
	}
	return Column(qualifier + "." + string(c))
}

// Ref returns an explicit column reference, preserving identifier boundaries.
func (c Column) Ref() Expression {
	return Expression{sql: string(c), node: columnRefExpression}
}

// Eq compares the column to a value or [Expression]; nil means IS NULL.
func (c Column) Eq(v any) Condition { return Eq(c, v) }

// Ne compares the column for inequality; nil means IS NOT NULL.
func (c Column) Ne(v any) Condition { return Ne(c, v) }

// Gt compares the column using >.
func (c Column) Gt(v any) Condition { return Gt(c, v) }

// Ge compares the column using >=.
func (c Column) Ge(v any) Condition { return Ge(c, v) }

// Lt compares the column using <.
func (c Column) Lt(v any) Condition { return Lt(c, v) }

// Le compares the column using <=.
func (c Column) Le(v any) Condition { return Le(c, v) }

// IsNull tests the column for NULL.
func (c Column) IsNull() Condition { return IsNull(c) }

// IsNotNull tests the column for a non-NULL value.
func (c Column) IsNotNull() Condition { return IsNotNull(c) }

// Between tests an inclusive range of values or [Expression] values.
func (c Column) Between(low, high any) Condition { return Between(c, low, high) }

// NotBetween tests whether the column lies outside an inclusive range.
func (c Column) NotBetween(low, high any) Condition { return NotBetween(c, low, high) }

// Like matches a pattern with an optional single-character ESCAPE value.
func (c Column) Like(pattern any, escape ...string) Condition {
	return Like(c, pattern, escape...)
}

// NotLike negates a LIKE pattern match.
func (c Column) NotLike(pattern any, escape ...string) Condition {
	return NotLike(c, pattern, escape...)
}

// In tests membership in a value list. An empty list is false.
func (c Column) In(values ...any) Condition { return In(c, values...) }

// NotIn tests non-membership in a value list. An empty list is true.
func (c Column) NotIn(values ...any) Condition { return NotIn(c, values...) }

// InSlice tests membership in a typed slice, copied at this call.
// Nil and empty slices are false; elements are not deep-cloned.
func (c Column) InSlice[V any](values []V) Condition { return InSlice(c, values) }

// NotInSlice tests non-membership in a typed slice, copied at this call.
// Nil and empty slices are true; elements are not deep-cloned.
func (c Column) NotInSlice[V any](values []V) Condition { return NotInSlice(c, values) }

// Set assigns a bound value or [Expression] to the column.
func (c Column) Set(v any) Updater { return Set(c, v) }

// Add adds a number or [Expression] to the column, following [Add]'s binding rules.
func (c Column) Add[V ArithmeticOperand](v V) Updater { return Add(c, v) }

// Sub subtracts a number or [Expression] from the column, following [Sub]'s binding rules.
func (c Column) Sub[V ArithmeticOperand](v V) Updater { return Sub(c, v) }

// Mul multiplies the column by a number or [Expression], following [Mul]'s binding rules.
func (c Column) Mul[V ArithmeticOperand](v V) Updater { return Mul(c, v) }

// Div divides the column by a number or [Expression], following [Div]'s database rules.
func (c Column) Div[V ArithmeticOperand](v V) Updater { return Div(c, v) }

// Inc increments the column by the SQL literal 1.
func (c Column) Inc() Updater { return Inc(c) }

// Dec decrements the column by the SQL literal 1.
func (c Column) Dec() Updater { return Dec(c) }

// Asc returns an ascending ordering term.
func (c Column) Asc() SortColumn { return c.sortColumn(Asc) }

// Desc returns a descending ordering term.
func (c Column) Desc() SortColumn { return c.sortColumn(Desc) }

func (c Column) sortColumn(order Order) SortColumn {
	term := SortColumn{Column: c.Name(), Order: order}
	if term.Column != string(c) {
		term.Expr = new(c.Ref())
	}
	return term
}

// EqColumn compares two column paths for equality. Unlike [Column.Eq], its right
// operand is always a column reference. Strings and defined string types are accepted.
func (c Column) EqColumn[C ~string](right C) Condition { return eqColumn(c, right) }

// InQuery compares the column to a one-column subquery, snapshotted at this call.
func (c Column) InQuery(q *SelectBuilder) Condition { return inQuery(c, q, " IN ") }

// NotInQuery compares the column to a one-column subquery using NOT IN.
func (c Column) NotInQuery(q *SelectBuilder) Condition { return inQuery(c, q, " NOT IN ") }

// As returns a named selection for [SelectBuilder.SelectNamedColumns].
// The alias is one identifier, not a qualifying path, and does not change
// the column itself.
func (c Column) As(alias string) NamedColumn { return NamedColumn{Name: string(c), Alias: alias} }

// InsertValue pairs the column name with an inserted value for [InsertBuilder.Row].
// Use an unqualified column name, as required by the INSERT column list.
func (c Column) InsertValue(v any) ColumnValue { return NewColumnValue(c, v) }

// Count counts non-NULL column values.
func (c Column) Count() Expression { return c.aggregate(countExpression) }

// CountDistinct counts distinct non-NULL column values.
func (c Column) CountDistinct() Expression { return c.aggregate(countDistinctExpression) }

// Sum sums the column values.
func (c Column) Sum() Expression { return c.aggregate(sumExpression) }

// Min returns the minimum column value.
func (c Column) Min() Expression { return c.aggregate(minExpression) }

// Max returns the maximum column value.
func (c Column) Max() Expression { return c.aggregate(maxExpression) }

// Avg averages the column values.
func (c Column) Avg() Expression { return c.aggregate(avgExpression) }

func (c Column) aggregate(kind expressionKind) Expression {
	if c.hasIdentMarker() {
		// Independently constructed marked aggregates have distinct identities
		// when nested in parameterized expressions.
		return Expression{sql: string(c), node: new(columnAggregate(kind))}
	}
	return Expression{sql: string(c), node: kind}
}

// Cast converts the column to a trusted SQL type specification.
func (c Column) Cast(typeSQL string) Expression { return Cast(c.Ref(), typeSQL) }

// Coalesce returns the first non-NULL value, starting with this column.
// At least one fallback value or [Expression] is required.
func (c Column) Coalesce(values ...any) Expression {
	args := make([]any, 1, 1+len(values))
	args[0] = c.Ref()
	return Coalesce(append(args, values...)...)
}

// NullIf returns NULL when the column equals v. Use [Column.Ref] for a column-valued v.
func (c Column) NullIf(v any) Expression { return NullIf(c.Ref(), v) }
