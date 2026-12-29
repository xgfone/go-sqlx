// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"testing"

	"github.com/xgfone/go-sqlx/dialect"
	"github.com/xgfone/go-sqlx/sqltype"
)

func TestColumnAsIdent(t *testing.T) {
	const path Column = "a.b"
	name := path.AsIdent()
	if name == path || name.AsIdent() != name || Column("id").AsIdent() != "id" {
		t.Fatal("AsIdent must preserve simple names and already marked identifiers")
	}

	qualified := name.Qualify("u").Qualify("app")
	if name.String() != "a.b" ||
		qualified.Name() != "app.u.a.b" ||
		fmt.Sprint(qualified) != "app.u.a.b" {
		t.Fatal("unexpected display name", name, qualified)
	}

	q := SelectColumns(path, name, qualified).SelectExpr(qualified.Ref(), name.CountDistinct()).
		SelectNamedColumns(name.As("x.y")).Where(Eq(qualified, 1)).Sort(qualified.Asc()).
		SetDialect(dialect.Postgres)
	checkSQL(t, q, `SELECT "a"."b", "a.b", "app"."u"."a.b", "app"."u"."a.b", COUNT(DISTINCT "a.b"), "a.b" AS "x.y" WHERE ("app"."u"."a.b" = $1) ORDER BY "app"."u"."a.b" ASC`, 1)
	if got := q.SelectedNames(); !slices.Equal(got, []string{"b", "a.b", "a.b", "a.b", "COUNT(DISTINCT a.b)", "x.y"}) {
		t.Fatal(got)
	}
	if got := q.SelectedColumns(); !slices.Equal(got, []string{"a.b", "a.b", "app.u.a.b", "app.u.a.b", "COUNT(DISTINCT a.b)", "a.b"}) {
		t.Fatal(got)
	}
	checkSQL(t, SelectColumns(qualified.AsIdent()).SetDialect(dialect.Postgres), `SELECT "app.u.a.b"`)
}

func TestColumnAsIdentSpecialNames(t *testing.T) {
	star := Column("*").AsIdent()
	checkSQL(t, SelectColumns("u.*").SelectExpr(Column("u.*").Ref()).SetDialect(dialect.Postgres),
		`SELECT "u".*, "u"."*"`)
	checkSQL(t, SelectColumns("*", star, star.Qualify("u"), Column(`.a."b`).AsIdent()).
		SelectExpr(star.Count()).SetDialect(dialect.Postgres),
		`SELECT *, "*", "u"."*", ".a.""b", COUNT("*")`)
	if got := star.Ref().build(dialect.Postgres); got != `"*"` {
		t.Fatal(got)
	}
	checkBuildError(t, SelectColumns(Column("").AsIdent()))
	checkBuildError(t, SelectColumns(Column("a\x00b.c").AsIdent()))
	checkBuildError(t, SelectColumns(Column("\x00id")))
	checkBuildError(t, Insert().Into("items").Row(Column("a.\x00").InsertValue(1)))
	checkBuildError(t, Insert().Into("items").Row(NewColumnValue("\x00a.b", 1)))
}

func TestSelectColumnsMixedPaths(t *testing.T) {
	path := Column("u.id")
	name := Column("a.b").AsIdent().Qualify("u")
	q := Select("first").SelectColumns(path, name).SelectNamedColumns(name.As("x"), path.As("y")).
		SelectExpr(path.Ref(), name.Ref()).Sort(path.Asc(), name.Desc()).SetDialect(dialect.Postgres)
	checkSQL(t, q, `SELECT "first", "u"."id", "u"."a.b", "u"."a.b" AS "x", "u"."id" AS "y", "u"."id", "u"."a.b" ORDER BY "u"."id" ASC, "u"."a.b" DESC`)
	if got := q.SelectedNames(); !slices.Equal(got, []string{"first", "id", "a.b", "x", "y", "id", "a.b"}) {
		t.Fatal(got)
	}
}

func TestColumnAggregateRendering(t *testing.T) {
	c := Column("a.b").AsIdent().Qualify("u")
	ctx := NewBuildContext(dialect.Postgres)
	if got := ctx.Value(c.CountDistinct()); got != `COUNT(DISTINCT "u"."a.b")` {
		t.Fatal(got)
	}
	checkSQL(t, Select().SelectExpr(c.Sum().Filter(c.Gt(0)), c.Max().Over(Window())).
		SetDialect(dialect.Postgres),
		`SELECT SUM("u"."a.b") FILTER (WHERE ("u"."a.b" > $1)), MAX("u"."a.b") OVER ()`, 0)
	checkBuildError(t, Select().SelectExpr(c.CountDistinct().Over(Window())).SetDialect(dialect.SQLite))
}

func TestColumnExpressionParameterReuse(t *testing.T) {
	wrap := func(e Expression) Expression { return Expr("COALESCE(?, ?)", e, 0) }
	ref := Column("u.a").Ref()
	checkSQL(t, Select().SelectExpr(wrap(ref)).GroupByExpr(wrap(Ident("u", "a"))).
		SetDialect(dialect.Postgres),
		`SELECT COALESCE("u"."a", $1) GROUP BY COALESCE("u"."a", $1)`, 0)
	checkSQL(t, Select().SelectExpr(wrap(Ident("u.a"))).OrderByExpr(wrap(ref), Asc).
		SetDialect(dialect.Postgres),
		`SELECT COALESCE("u.a", $1) ORDER BY COALESCE("u"."a", $2) ASC`, 0, 0)

	c := Column("a.b").AsIdent()
	checkSQL(t, Select().SelectExpr(wrap(c.Ref())).GroupByExpr(wrap(Ident("a.b"))).
		SetDialect(dialect.Postgres),
		`SELECT COALESCE("a.b", $1) GROUP BY COALESCE("a.b", $1)`, 0)
	qualified := c.Qualify("u").Qualify("app").Ref()
	checkSQL(t, Select().SelectExpr(wrap(Ident("app", "u", "a.b"))).GroupByExpr(wrap(qualified)).
		SetDialect(dialect.Postgres),
		`SELECT COALESCE("app"."u"."a.b", $1) GROUP BY COALESCE("app"."u"."a.b", $1)`, 0)
	checkSQL(t, Select().SelectExpr(wrap(c.Ref())).OrderByExpr(wrap(Column("a.b").Ref()), Asc).
		SetDialect(dialect.Postgres),
		`SELECT COALESCE("a.b", $1) ORDER BY COALESCE("a"."b", $2) ASC`, 0, 0)
	star := Column("*").AsIdent().Qualify("u").Ref()
	checkSQL(t, Select().SelectExpr(wrap(star)).GroupByExpr(wrap(Column("u.*").Ref())).
		SetDialect(dialect.Postgres),
		`SELECT COALESCE("u"."*", $1) GROUP BY COALESCE("u"."*", $1)`, 0)

	count := c.Count()
	q := Select().SelectExpr(wrap(count)).SetDialect(dialect.Postgres)
	checkSQL(t, q.Clone().OrderByExpr(wrap(count), Asc),
		`SELECT COALESCE(COUNT("a.b"), $1) ORDER BY COALESCE(COUNT("a.b"), $1) ASC`, 0)
	checkSQL(t, q.OrderByExpr(wrap(c.Count()), Asc),
		`SELECT COALESCE(COUNT("a.b"), $1) ORDER BY COALESCE(COUNT("a.b"), $2) ASC`, 0, 0)
}

func TestColumnAsIdentWrites(t *testing.T) {
	const path Column = "a.b"
	name := path.AsIdent()
	typed := name.Typed[int]()
	for _, v := range []ColumnValue{
		path.InsertValue(1),
		name.InsertValue(1),
		NewColumnValue(name, 1),
		typed.InsertValue(1),
	} {
		checkSQL(t, Insert().Into("items").Row(v).SetDialect(dialect.Postgres),
			`INSERT INTO "items" ("a.b") VALUES ($1)`, 1)
	}
	checkSQL(t, Update().Table("items").Set(path.Set(1), name.Set(2)).SetDialect(dialect.MySQL),
		"UPDATE `items` SET `a`.`b`=?, `a.b`=?", 1, 2)
	checkSQL(t, Update().Table("items").Set(typed.Inc()).Where(typed.Eq(2)).SetDialect(dialect.Postgres),
		`UPDATE "items" SET "a.b"="a.b" + 1 WHERE ("a.b" = $1)`, 2)
	checkSQL(t, Update().Table("items").Set(Add(name, 2)).Where(name.EqColumn(name.Qualify("u"))).
		SetDialect(dialect.Postgres), `UPDATE "items" SET "a.b"="a.b" + $1 WHERE "a.b"="u"."a.b"`, 2)
	checkSQL(t, SelectColumns(name).Where(name.InQuery(SelectColumns(name).From("t"))).
		SetDialect(dialect.Postgres), `SELECT "a.b" WHERE "a.b" IN (SELECT "a.b" FROM "t")`)
}

func TestColumnAsIdentSQLite(t *testing.T) {
	ctx := t.Context()
	db := openSQLiteTestDB(t)
	_, err := db.ExecContext(ctx, `CREATE TABLE a (b TEXT DEFAULT 'path', "a.b" TEXT, ".a.b" TEXT)`)
	if err != nil {
		t.Fatal(err)
	}

	const path Column = "a.b"
	name := path.AsIdent()
	dotted := Column(".a.b").AsIdent()
	_, err = db.Insert().Into("a").Row(name.InsertValue("one"), dotted.InsertValue("dot")).ExecContext(ctx)
	if err != nil {
		t.Fatal(err)
	}

	_, err = db.Update().Table("a").Set(name.Set("two")).Where(name.Eq("one")).ExecContext(ctx)
	if err != nil {
		t.Fatal(err)
	}

	var a, b, c string
	err = db.SelectColumns(path, name.Qualify("a"), dotted).From("a").QueryRowContext(ctx).Scan(&a, &b, &c)
	if err != nil || a != "path" || b != "two" || c != "dot" {
		t.Fatal(a, b, c, err)
	}
}

func TestColumnAsIdentData(t *testing.T) {
	type record struct {
		Name string `sql:"a.b,maxlen=3"`
	}

	rule := mustRuleColumnFromStruct[record](t, "a.b")
	c := rule.Column()
	plain := Column("a.b")
	if fmt.Sprint(rule) != "a.b" || fmt.Sprint(c.Typed[string]()) != "a.b" {
		t.Fatal("unexpected column display name")
	}

	checkSQL(t, Update().Table("t").Set(c.Set(c)).Where(c.Eq(Value(c))).SetDialect(dialect.Postgres),
		`UPDATE "t" SET "a.b"=$1 WHERE ("a.b" = $2)`, plain, plain)
	checkSQL(t, SelectColumns(c).Where(c.Eq(sql.Named("v", c)), c.Ne(sql.Named("v", plain))).
		SetDialect(dialect.SQLite), `SELECT "a.b" WHERE (("a.b" = @v) AND ("a.b" <> @v))`, sql.Named("v", plain))
	checkSQL(t, Insert().Into("t").Row(rule.InsertValue(c)).SetDialect(dialect.Postgres),
		`INSERT INTO "t" ("a.b") VALUES ($1)`, plain)
	limited := Column("label").WithValueRule(sqltype.StringLimit{Max: 3})
	if got, err := limited.Apply(Value(sql.Named("v", c))); err != nil || got != sql.Named("v", "a.b") {
		t.Fatal(got, err)
	}

	template := mustCompileTemplate(t, Update().Table("t").Set(c.Set(Param(0))).Where(c.Eq(c)))
	_, args, err := template.Bind(c.Qualify("u"))
	if err != nil || !slices.Equal(args, []any{Column("u.a.b"), plain}) {
		t.Fatal(args, err)
	}
}

func TestDBForwardsColumnArgs(t *testing.T) {
	c := Column("a.b").AsIdent()
	named := sql.Named("n", c)
	args := []any{c, named}
	calls := 0
	check := func(method string, got []any, _ error) {
		calls++
		if len(got) != len(args) || &got[0] != &args[0] || got[0] != c || got[1] != named {
			t.Errorf("%s copied or changed the arguments", method)
		}
	}
	db := DB{Executor: WrapExecutor(&wrapperResultExecutor{}, check)}
	db.ExecContext(t.Context(), "exec", args...)
	db.QueryContext(t.Context(), "query", args...)
	db.QueryRowContext(t.Context(), "queryRow", args...)
	if calls != 3 {
		t.Fatalf("executor called %d times, want 3", calls)
	}
}

func TestColumnAsIdentDataSQLite(t *testing.T) {
	ctx := t.Context()
	db := openSQLiteTestDB(t)
	if _, err := db.ExecContext(ctx, `CREATE TABLE t (label TEXT)`); err != nil {
		t.Fatal(err)
	}

	c := Column("a.b").AsIdent()
	_, err := db.Insert().Into("t").Row(Column("label").InsertValue(&c)).ExecContext(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// The SQLite test driver forwards only positional values to Python.
	runner := db.WithExecutor(templateTestExecutor{
		exec: func(ctx context.Context, query string, args ...any) (sql.Result, error) {
			if query != "INSERT INTO t VALUES (@n)" || !slices.Equal(args, []any{sql.Named("n", "a.b")}) {
				t.Fatalf("unexpected named insert: %q %#v", query, args)
			}
			return db.ExecContext(ctx, "INSERT INTO t VALUES (?)", args[0].(sql.NamedArg).Value)
		},
	})
	_, err = runner.ExecContext(ctx, "INSERT INTO t VALUES (@n)", sql.Named("n", c.String()))
	if err != nil {
		t.Fatal(err)
	}

	template := mustCompileTemplate(t, db.Insert().Into("t").Columns("label").Values(Param(0)))
	if _, err := template.ExecContext(ctx, db, c); err != nil {
		t.Fatal(err)
	}

	var n int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM t WHERE hex(label)='612E62' AND label=?", c.String()).Scan(&n)
	if err != nil || n != 3 || c == "a.b" {
		t.Fatal(n, err)
	}
	checkSQL(t, Select("id").Where(Eq("v", "\x00a.b")).SetDialect(dialect.SQLite),
		`SELECT "id" WHERE ("v" = ?)`, "\x00a.b")
}

func TestColumnAsIdentStructData(t *testing.T) {
	type record struct {
		Label Column  `sql:"label,maxlen=3"`
		Short *Column `sql:"short,maxlen=2,overflow=truncate"`
	}

	c := Column("a.b").AsIdent()
	for _, mode := range []string{"Struct", "Structs", "Plan"} {
		b, err := lengthTestInsert(mode, record{Label: c, Short: &c})
		if err != nil {
			t.Fatal(mode, err)
		}
		checkSQL(t, b, `INSERT INTO "items" ("label", "short") VALUES ($1, $2)`, Column("a.b"), "a.")
	}
}

func TestColumnMarkerRawPaths(t *testing.T) {
	const raw = "\x00a.b"
	type path string
	for _, b := range []SQLBuilder{
		Select(raw), Select("id").From("u." + raw), Select("id").Where(Eq(raw, 1)),
		Select("id").Where(Column("a.b").AsIdent().EqColumn(raw)),
		Select("id").Where(InQuery(raw, Select("id"))),
		Select().SelectExpr(Count(raw)), Select("id").OrderByAsc(raw),
		Update().Table(raw).Set(Set("v", 1)), Update().Table("t").Set(Set(raw, 1)),
		Insert().Into(raw).Columns("v").Values(1), Delete().From(raw),
		Update().Table("t").Set(NewTypedColumn[int](raw).Set(1)),
		Insert().Into("t").Row(NewNumericColumn[int](path(raw)).InsertValue(1)),
		Select("id").Where(NewTypedColumn[int]("u." + raw).Eq(1)),
		SelectColumns(Column("b").Qualify("\x00a")),
		Select().SelectExpr(NewTypedColumn[int]("b").Qualify("u.\x00a").Ref()),
	} {
		checkBuildError(t, b)
	}

	type record struct {
		Name string `sql:"\x00a.b,maxlen=3"`
	}

	if _, err := RuleColumnFromStruct[record](raw); err == nil {
		t.Fatal("accepted a NUL in a raw model column")
	}
	checkBuildError(t, Insert().Into("t").Struct(record{Name: "v"}))
}

func TestColumnQualifiedQuery(t *testing.T) {
	const id Column = "id"
	const userID Column = "user_id"
	uid, oid := id.Qualify("u"), userID.Qualify("o")
	if id.Column() != id || id.Name() != "id" || id.Qualify("") != id ||
		id.Qualify("users").Qualify("app") != "app.users.id" {
		t.Fatal("Qualify must prepend without changing the original column")
	}

	columns := []Column{uid, oid}
	q := Select().SelectColumns(columns...).Select("name").
		FromAlias("users", "u").Join("orders", "o", uid.EqColumn(oid)).Where(Eq(uid, 123)).
		Sort(uid.Asc(), oid.Desc()).SetDialect(dialect.Postgres)

	columns[0] = Column("changed")
	checkSQL(t, q,
		`SELECT "u"."id", "o"."user_id", "name" FROM "users" AS "u" INNER JOIN "orders" AS "o" ON "u"."id"="o"."user_id" WHERE ("u"."id" = $1) ORDER BY "u"."id" ASC, "o"."user_id" DESC`, 123)
	checkSQL(t, Select("id").SelectColumns().SetDialect(dialect.Postgres), `SELECT "id"`)
}

func TestSelectColumnsEntrypoints(t *testing.T) {
	const id Column = "id"
	db := &DB{Dialect: dialect.Postgres}
	table := db.NewTable("users")
	oper := NewOper[struct{}]("users").WithDB(db).Where(id.Eq(7)).
		WithStructSorter(id.Desc()).WithBindConfig(BindConfig{})
	checkSQL(t, SelectColumns(id).SetDialect(dialect.Postgres), `SELECT "id"`)
	checkSQL(t, db.SelectColumns(id), `SELECT "id"`)
	checkSQL(t, table.SelectColumns(id), `SELECT "id" FROM "users"`)

	q := oper.SelectColumns(id)
	checkSQL(t, q, `SELECT "id" FROM "users" WHERE ("id" = $1)`, 7)
	if q.DB() != db || q.bconfig != oper.bindConfig {
		t.Fatal("SelectColumns lost operation configuration")
	}
	checkSQL(t, oper.SelectColumns().Select("id"),
		`SELECT "id" FROM "users" WHERE ("id" = $1)`, 7)
}

func TestSelectColumnsSliceExpansion(t *testing.T) {
	testSelectColumnsSlice(t, []Column{"id", "name"})
	rule := ValueRuleFunc(func(any) (any, error) {
		t.Fatal("selecting a column must not apply its rule")
		return nil, nil
	})

	name := Column("name").WithValueRule(rule)
	testSelectColumnsSlice(t, []Column{Column("id").Column(), name.Column()})
	checkSQL(t,
		Select("id", name.Name()).Where(Eq(name.Column(), "unchanged")).
			SetDialect(dialect.Postgres),
		`SELECT "id", "name" WHERE ("name" = $1)`, "unchanged")
}

func testSelectColumnsSlice(t *testing.T, columns []Column) {
	t.Helper()
	db := &DB{Dialect: dialect.Postgres}
	table := db.NewTable("users")
	oper := NewOper[struct{}]("users").WithDB(db).Where(Eq("id", 7))
	checkSQL(t, SelectColumns(columns...).SetDialect(dialect.Postgres), `SELECT "id", "name"`)
	checkSQL(t, db.SelectColumns(columns...), `SELECT "id", "name"`)
	checkSQL(t, table.SelectColumns(columns...), `SELECT "id", "name" FROM "users"`)
	checkSQL(t, oper.SelectColumns(columns...), `SELECT "id", "name" FROM "users" WHERE ("id" = $1)`, 7)
	checkSQL(t, db.Select("other").SelectColumns(columns...), `SELECT "other", "id", "name"`)
	checkSQL(t, db.SelectColumns(columns[:0]...).Select("id"), `SELECT "id"`)
}

func TestColumnEqColumnStringPaths(t *testing.T) {
	const id Column = "u.id"
	type path string
	right := "o.user_id"
	for _, cond := range []Condition{id.EqColumn(right), id.EqColumn(path(right)), id.EqColumn("o.user_id")} {
		checkSQL(t, Select("id").Where(cond).SetDialect(dialect.Postgres),
			`SELECT "id" WHERE "u"."id"="o"."user_id"`)
	}
}

func TestColumnSubquerySnapshot(t *testing.T) {
	const id Column = "id"
	sub := Select("user_id").From("orders").Where(Eq("active", true))
	q := SelectColumns(id).Where(id.InQuery(sub), id.NotInQuery(sub)).SetDialect(dialect.Postgres)
	sub.Where(Eq("changed", 1))
	checkSQL(t, q,
		`SELECT "id" WHERE ("id" IN (SELECT "user_id" FROM "orders" WHERE ("active" = $1)) AND "id" NOT IN (SELECT "user_id" FROM "orders" WHERE ("active" = $2)))`,
		true, true)
}

func TestColumnExpressionsAndNamedValues(t *testing.T) {
	const amount Column = "amount"
	c := amount.Qualify("o")
	checkSQL(t,
		Select().SelectExpr(c.Count(), c.CountDistinct(), c.Sum(), c.Min(), c.Max(), c.Avg()).
			FromAlias("orders", "o").SetDialect(dialect.Postgres),
		`SELECT COUNT("o"."amount"), COUNT(DISTINCT "o"."amount"), SUM("o"."amount"), MIN("o"."amount"), MAX("o"."amount"), AVG("o"."amount") FROM "orders" AS "o"`)
	checkSQL(t,
		Select().SelectNamedColumns(c.As("order.amount")).FromAlias("orders", "o").SetDialect(dialect.Postgres),
		`SELECT "o"."amount" AS "order.amount" FROM "orders" AS "o"`)
	checkSQL(t,
		Insert().Into("orders").Row(amount.InsertValue(12)).SetDialect(dialect.Postgres),
		`INSERT INTO "orders" ("amount") VALUES ($1)`,
		12)

	values := []any{0}
	e := amount.Coalesce(values...)
	values[0] = 99
	checkSQL(t,
		Select().SelectExpr(amount.Cast("BIGINT"), e, amount.NullIf(0), amount.NullIf(Column("backup").Ref())).SetDialect(dialect.Postgres),
		`SELECT CAST("amount" AS BIGINT), COALESCE("amount", $1), NULLIF("amount", $2), NULLIF("amount", "backup")`,
		0, 0)
	checkBuildError(t, Select().SelectExpr(amount.Coalesce()))
}

func TestColumnReferenceAndValue(t *testing.T) {
	const id Column = "id"
	const backup Column = "backup_id"
	checkSQL(t,
		Update().Table("users").Set(backup.Set(id.Ref())).Where(id.Eq(123)).SetDialect(dialect.Postgres),
		`UPDATE "users" SET "backup_id"="id" WHERE ("id" = $1)`, 123)
	checkSQL(t,
		Update().Table("users").Set(backup.Set(id)).Where(id.Eq(backup)).SetDialect(dialect.Postgres),
		`UPDATE "users" SET "backup_id"=$1 WHERE ("id" = $2)`, id, backup)
	checkSQL(t,
		Select().SelectExpr(Column(`i"d`).Qualify(`u"x`).Ref()).SetDialect(dialect.Postgres),
		`SELECT "u""x"."i""d"`)
}

func TestColumnPredicateSemantics(t *testing.T) {
	const id Column = "id"
	checkSQL(t,
		Select("id").Where(id.Eq(nil), id.Ne(nil), id.In(), id.NotIn()).SetDialect(dialect.Postgres),
		`SELECT "id" WHERE (("id" IS NULL) AND ("id" IS NOT NULL) AND (1=0) AND (1=1))`)
	checkSQL(t,
		Select("id").Where(id.Between(1, 3), id.Like("a!_%", "!")).SetDialect(dialect.Postgres),
		`SELECT "id" WHERE (("id" BETWEEN $1 AND $2) AND ("id" LIKE $3 ESCAPE $4))`, 1, 3, "a!_%", "!")
}
