// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"testing"

	"github.com/xgfone/go-sqlx/dialect"
)

var columnBenchmarkExpr Expression
var columnBenchmarkCond Condition

func BenchmarkColumn(b *testing.B) {
	for _, tc := range []struct {
		name string
		col  Column
	}{
		{"Path", "u.id"},
		{"Ident", Column("a.b").AsIdent()},
		{"QualifiedIdent", Column("a.b").AsIdent().Qualify("u")},
	} {
		c := tc.col
		b.Run(tc.name+"/Ref", func(b *testing.B) {
			for b.Loop() {
				columnBenchmarkExpr = c.Ref()
			}
		})
		b.Run(tc.name+"/CountDistinct", func(b *testing.B) {
			for b.Loop() {
				columnBenchmarkExpr = c.CountDistinct()
			}
		})
		b.Run(tc.name+"/Eq", func(b *testing.B) {
			for b.Loop() {
				columnBenchmarkCond = c.Eq(7)
			}
		})

		query := func() *SelectBuilder {
			return SelectColumns(c).SelectExpr(c.CountDistinct()).FromAlias("items", "u").
				Where(c.Gt(7)).GroupByExpr(c.Ref()).SetDialect(dialect.Postgres)
		}
		b.Run(tc.name+"/Build", func(b *testing.B) {
			q := query()
			for b.Loop() {
				expressionHelperSQL, _ = q.MustBuild()
			}
		})
		b.Run(tc.name+"/NewAndBuild", func(b *testing.B) {
			for b.Loop() {
				expressionHelperSQL, _ = query().MustBuild()
			}
		})
	}
}
