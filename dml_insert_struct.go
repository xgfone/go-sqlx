// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"fmt"
	"reflect"

	"github.com/xgfone/go-sqlx/internal/rowbind"
)

// Struct appends one row. Explicit [InsertBuilder.Columns] select fields and
// include zero values. Otherwise omission tags are honored and every row must
// have the same column set. If all mapped fields are omitted, Struct uses
// [InsertBuilder.DefaultValues] as the single INSERT source, discarding inferred
// columns from cleared rows. SQL tag options maxlen, overflow and lenunit apply
// string limits immediately without changing s. Errors are retained for
// [InsertBuilder.Build]/[InsertBuilder.Compile]/[InsertBuilder.ExecContext].
// Source conflicts are retained immediately; ClearValues preserves those errors
// and Reset clears them. Clear sources before switching to another source kind.
func (b *InsertBuilder) Struct(s any) *InsertBuilder {
	b.mutate(func() { b.appendStruct(s) })
	return b
}

func (b *InsertBuilder) appendStruct(s any) {
	if !b.checkInsertRows() {
		return
	}
	v, e := rowbind.StructValue(s)
	if e != nil {
		panic(e)
	}

	meta, e := rowbind.Describe(v.Type())
	if e != nil {
		panic(e)
	}

	var row []ColumnValue
	if b.explicitColumns {
		for _, col := range b.columns {
			f := meta.Field(col)
			if f == nil {
				panic(fmt.Sprintf("unknown struct column %q", col))
			}

			fv, e := rowbind.FieldValue(v, f.Indexes, false)
			if e != nil {
				panic(e)
			}

			row = append(row, NewColumnValue(col, insertField(fv, f)))
		}
	} else {
		for _, f := range meta.Fields() {
			fv, e := rowbind.FieldValue(v, f.Indexes, false)
			if e != nil {
				panic(e)
			}

			if f.IgnoreZero && (!fv.IsValid() || isZero(fv, f.LimitValuer)) {
				continue
			}

			row = append(row, NewColumnValue(f.Column, insertField(fv, &f)))
		}
		if len(row) == 0 && len(meta.Fields()) > 0 {
			if b.values.rows != 0 {
				b.fail(errInsertSourceConflict)
				return
			}
			if b.values.rows == 0 && b.source == nil {
				// ClearValues retains the previous projection. With no remaining
				// source, these implicit columns no longer describe the default row.
				b.columns = nil
			}
			b.DefaultValues()
			return
		}
	}
	b.appendNamedRow(row)
}

// Structs appends a slice of structs or pointers using a fixed set of mapped columns.
// Without explicit [InsertBuilder.Columns], zero fields tagged omitempty or omitzero
// use database defaults. MySQL/PostgreSQL render DEFAULT cells; SQLite omits those
// columns, splitting statements when necessary. [InsertBuilder.ExecContext] executes
// split statements atomically; [InsertBuilder.BuildBatch] exposes them without execution.
// Explicit [InsertBuilder.Columns] select fields in that order and include their actual
// zero values.
//
// Empty slices append no rows; an otherwise empty insert still fails [InsertBuilder.Build].
// String limits in SQL tags apply during extraction, as with [InsertBuilder.Struct].
func (b *InsertBuilder) Structs(slice any) *InsertBuilder {
	b.mutate(func() { b.appendStructs(slice) })
	return b
}

func (b *InsertBuilder) appendStructs(slice any) {
	v := reflect.ValueOf(slice)
	if !v.IsValid() || v.Kind() != reflect.Slice {
		panic("Structs requires a slice")
	}
	if v.Len() == 0 {
		return
	}
	if !b.checkInsertRows() {
		return
	}

	count := v.Len()

	// Resolve field order once for a homogeneous batch. Interface slices
	// may contain different models, so refresh it when the model changes.
	var model reflect.Type
	// Small projections stay on the stack; larger ones grow once per batch.
	var storage [16]structInsertField
	fields := storage[:0]
	columnIndexes := make(map[string]int)
	defer b.values.discardPending()
	for i := 0; i < v.Len(); i++ {
		v, err := rowbind.StructValue(v.Index(i).Interface())
		if err != nil {
			panic(err)
		}

		if v.Type() != model {
			fields = b.structInsertFields(v.Type(), fields, columnIndexes)
			if model == nil {
				b.values.grow(count, len(fields))
			}
			model = v.Type()
		}

		// Store the final argument row directly, without named-value
		// intermediates, a per-row map, or a second argument-slice copy.
		row := b.values.nextRow(len(fields))
		for _, entry := range fields {
			row[entry.column] = entry.read(v, b.explicitColumns)
		}

		if len(b.columns) == 0 {
			b.columns = make([]string, len(fields))
			for j, entry := range fields {
				b.columns[j] = entry.field.Column
			}
		}

		b.values.commitRow(len(row))
		if b.err != nil {
			return
		}
	}
}
