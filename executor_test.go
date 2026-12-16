// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	"github.com/xgfone/go-sqlx/dialect"
)

// These fixture transactions exercise [database/sql]'s actual transaction dispatch.
type txConnector struct{ f *txFixture }

type txDriver struct{}

type txFixture struct {
	begun     int
	execs     int
	rolled    int
	committed int
	query     string

	beginContext context.Context
	options      driver.TxOptions
	beginErr     error
	commitErr    error
	rollbackErr  error
}

func (txDriver) Open(string) (driver.Conn, error) { return nil, errors.New("connector required") }

func (c txConnector) Driver() driver.Driver { return txDriver{} }

func (c txConnector) Connect(context.Context) (driver.Conn, error) { return &txConn{c.f}, nil }

type txConn struct{ f *txFixture }

func (c *txConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unexpected prepare") }

func (c *txConn) Close() error { return nil }

func (c *txConn) Begin() (driver.Tx, error) {
	c.f.begun++
	if c.f.beginErr != nil {
		return nil, c.f.beginErr
	}
	return &txState{c.f}, nil
}

func (c *txConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.f.beginContext = ctx
	c.f.options = opts
	return c.Begin()
}

func (c *txConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.f.execs++
	c.f.query = q
	return driver.RowsAffected(1), nil
}

type txState struct{ f *txFixture }

func (t *txState) Commit() error { t.f.committed++; return t.f.commitErr }

func (t *txState) Rollback() error { t.f.rolled++; return t.f.rollbackErr }

func TestDBBeginTxUnsupported(t *testing.T) {
	for _, tc := range []struct {
		name     string
		executor Executor
	}{
		{name: "nil executor"},
		{name: "executor without TxBeginner", executor: nilRowsExecutor{}},
		{name: "wrapped executor without TxBeginner", executor: executorLayer{
			executorLayer{nilRowsExecutor{}},
		}},
		{name: "existing transaction", executor: new(sql.Tx)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := &DB{Executor: tc.executor}
			tx, err := db.BeginTx(t.Context(), nil)
			if tx != nil || !errors.Is(err, ErrTxUnsupported) {
				t.Fatalf("got (%v, %v); want (nil, ErrTxUnsupported)", tx, err)
			}
		})
	}
}

func TestTransactionExecutor(t *testing.T) {
	f := &txFixture{}
	std := sql.OpenDB(txConnector{f})
	defer std.Close() //nolint:errcheck

	db := &DB{Dialect: dialect.Postgres, Executor: std}
	tx, e := db.BeginTx(context.Background(), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback() //nolint:errcheck

	_, e = db.Update().Table("t").Set(Set("value", 7)).SetExecutor(tx).ExecContext(context.Background())
	if e != nil {
		t.Fatal(e)
	}

	_, e = db.WithExecutor(tx).Delete().From("t").Where(Eq("id", 1)).ExecContext(context.Background())
	if e != nil {
		t.Fatal(e)
	}

	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}

	if f.begun != 1 || f.committed != 1 || f.execs != 2 {
		t.Fatalf("%+v", f)
	}

	_, e = db.WithExecutor(tx).Insert().Into("t").Values(1).ExecContext(context.Background())
	if !errors.Is(e, sql.ErrTxDone) {
		t.Fatal(e)
	}
}

type nilRowsExecutor struct{ Executor }

func (nilRowsExecutor) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, nil
}

func TestBuilderQueryRejectsNilExecutorRows(t *testing.T) {
	db := &DB{Dialect: dialect.Postgres, Executor: nilRowsExecutor{}}
	for _, err := range []error{
		db.Select("id").QueryRowsContext(context.Background()).Err(),
		db.Select("id").QueryRowContext(context.Background()).Err(),
		db.Insert().Into("t").Values(1).Returning("id").QueryRowsContext(context.Background()).Err(),
	} {
		if err == nil || !strings.Contains(err.Error(), "nil rows") {
			t.Fatalf("expected nil rows error, got %v", err)
		}
	}
}

type testDriverError struct{ kind error }

func (*testDriverError) Error() string { return "driver error" }

func init() {
	if err := RegisterErrorClassifier(func(e *testDriverError) error { return e.kind }); err != nil {
		panic(err)
	}
}

func TestErrorClassification(t *testing.T) {
	if err := RegisterErrorClassifier(func(*testDriverError) error { return nil }); err == nil {
		t.Fatal("duplicate classifier replaced the registered one")
	}
	if err := RegisterErrorClassifier(func(error) error { return ErrDuplicateKey }); err == nil {
		t.Fatal("an interface cannot match a concrete driver error type")
	}
	if err := RegisterErrorClassifier[*DuplicateKeyError](nil); err == nil {
		t.Fatal("accepted nil classifier")
	}

	unknown := &testDriverError{}
	var absent *testDriverError
	if ClassifyError(nil) != nil || ClassifyError(unknown) != unknown || ClassifyError(absent) != absent {
		t.Fatal("unrecognized error changed")
	}

	other := errors.New("another driver error category")
	native := &testDriverError{kind: other}
	cause := errors.Join(unknown, native)
	got := ClassifyError(cause)
	if !errors.Is(got, other) || errors.Is(got, ErrDuplicateKey) || !errors.Is(got, native) ||
		errors.Unwrap(got) != cause || got.Error() != cause.Error() || ClassifyError(got) != got {
		t.Fatalf("unexpected classification or error chain: %v", got)
	}
}

func TestDeferredDriverErrors(t *testing.T) {
	ctx := t.Context()
	cause := &testDriverError{kind: ErrDuplicateKey}
	db := bindTestDB(t, &bindFixture{columns: []string{"id"}, nextErr: cause})
	query := func() *Rows { return db.QueryRowsContext(ctx, "SELECT id") }
	raw := db.QueryRowContext(ctx, "SELECT id").Scan(new(int))
	if raw != cause {
		t.Fatalf("raw database/sql error changed: %v", raw)
	}
	rows := query()
	if rows.Next() {
		t.Fatal("unexpected row")
	}
	_, collectErr := query().Collect[int]()
	_, intoErr := query().CollectInto([]int(nil))
	type item struct {
		ID int `sql:"id"`
	}
	_, chunkErr := query().SetBinder(NewChunkedSliceRowsBinder[[]*item](2)).Collect[*item]()
	visitErr := query().Visit(func(int) (bool, error) { return true, nil })
	closeDB := bindTestDB(t, &bindFixture{columns: []string{"id"}, closeErr: cause})
	for name, err := range map[string]error{
		"manual":      ClassifyError(raw),
		"row":         db.QueryRowOneContext(ctx, "SELECT id").Scan(new(int)),
		"builder":     db.Select("id").From("items").QueryRowContext(ctx).Scan(new(int)),
		"iteration":   rows.Err(),
		"close":       closeDB.QueryRowsContext(ctx, "SELECT id").Close(),
		"bind":        query().Bind(new([]int)),
		"map":         query().SetBinder(NewMapSetBinder[map[int]struct{}]()).Bind(new(map[int]struct{})),
		"chunked":     chunkErr,
		"collect":     collectErr,
		"collectInto": intoErr,
		"visit":       visitErr,
	} {
		if !errors.Is(err, ErrDuplicateKey) || !errors.Is(err, cause) {
			t.Errorf("%s lost the driver error: %v", name, err)
		}
	}

	var bindErr *BindError
	if !errors.As(collectErr, &bindErr) || bindErr.Row != 1 {
		t.Fatalf("lost iteration position: %v", collectErr)
	}

	rows, _ = bindTestRows(t, int64(1))
	err := rows.Visit(func(int) (bool, error) { return false, cause })
	if errors.Is(err, ErrDuplicateKey) || errors.Unwrap(err) != cause {
		t.Fatal("visitor error was classified as a driver failure", err)
	}
}

func TestDuplicateKeyExecution(t *testing.T) {
	ctx := t.Context()
	cause := errors.New("driver constraint violation")
	exec := &wrapperResultExecutor{err: cause}
	db := &DB{Dialect: dialect.Postgres, Executor: exec}
	insert := db.Insert().Into("users").Columns("id").Values(Param(0))
	template := mustCompileTemplate(t, insert)
	if _, err := template.ExecContext(ctx, db, 1); err != cause {
		t.Fatalf("unadapted error changed: %v", err)
	}

	cause = &testDriverError{kind: ErrDuplicateKey}
	exec.err = cause
	type user struct{ ID int }
	users := NewOper[user]("users").WithDB(db)
	_, updateErr := db.Update().Table("users").Set(Set("id", 1)).ExecContext(ctx)
	_, templateErr := template.ExecContext(ctx, db, 1)
	_, standaloneErr := Insert().Into("users").Values(1).SetExecutor(exec).ExecContext(ctx)
	_, prepareErr := db.PrepareContext(ctx, "INSERT INTO users VALUES ($1)")
	returning := mustCompileTemplate(t, insert.Returning("id"))
	for name, err := range map[string]error{
		"insert":             users.Insert(ctx, user{ID: 1}),
		"batch":              users.InsertBatch(ctx, []user{{ID: 1}, {ID: 2}}),
		"update":             updateErr,
		"template":           templateErr,
		"standalone":         standaloneErr,
		"prepare":            prepareErr,
		"returning":          db.Insert().Into("users").Values(1).Returning("id").QueryRowContext(ctx).Err(),
		"returning template": returning.QueryRowsContext(ctx, db, 1).Err(),
	} {
		if !errors.Is(err, ErrDuplicateKey) || errors.Unwrap(err) != cause {
			t.Errorf("%s: expected duplicate key wrapping the driver error, got %v", name, err)
		}
	}
}
