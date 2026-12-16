// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sync"
)

var _ Executor = (*sql.DB)(nil)
var _ Executor = (*DB)(nil)
var _ Executor = (*sql.Tx)(nil)
var _ Executor = (*sql.Conn)(nil)
var _ TxBeginner = (*DB)(nil)

// ErrNoExecutor is returned when a builder, [DB.QueryRowsContext],
// [DB.QueryRowOneContext] or [StatementTemplate] cannot execute because
// no executor is configured.
var ErrNoExecutor = errors.New("sqlx: no executor configured")

// ErrDuplicateKey matches a primary key or unique constraint violation recognized
// by the driver adapter. Use [errors.Is] to test for it and [errors.As] to inspect
// the original driver error. Map binding collisions use [DuplicateKeyError].
var ErrDuplicateKey = errors.New("sqlx: duplicate key")

// Keep the driver's message and its original error chain intact.
type classifiedError struct {
	kind error
	error
}

func (e *classifiedError) Unwrap() error        { return e.error }
func (e *classifiedError) Is(target error) bool { return target == e.kind }

// A standalone *sql.Tx doesn't expose its driver. Dispatch on the concrete
// error type so the same adapter works with or without a bound DB.
var errorClassifiers sync.Map

func loadErrorClassifier(typ reflect.Type) func(error) error {
	fn, ok := errorClassifiers.Load(typ)
	if !ok {
		return nil
	}
	return fn.(func(error) error)
}

func storeErrorClassifier(typ reflect.Type, classify func(error) error) error {
	if _, loaded := errorClassifiers.LoadOrStore(typ, classify); loaded {
		return fmt.Errorf("sqlx: error classifier for %v already registered", typ)
	}
	return nil
}

// RegisterErrorClassifier registers a process-wide classifier for the exact
// concrete driver error type E. Duplicate registrations, interfaces and nil
// functions fail.
//
// Complete all registrations during initialization, before SQLx starts
// classifying errors. SQLx does not guarantee that registration can run
// concurrently with another registration or with [ClassifyError].
//
// The classifier must be safe for concurrent use and return a comparable
// sentinel for a recognized error or nil to leave it unchanged.
func RegisterErrorClassifier[E error](classify func(E) error) error {
	typ := reflect.TypeFor[E]()
	if typ.Kind() == reflect.Interface || classify == nil {
		return errors.New("sqlx: error classifier requires a concrete error type and a non-nil function")
	}
	return storeErrorClassifier(typ, func(err error) error { return classify(err.(E)) })
}

// ClassifyError adds an [errors.Is] match for the first recognized driver
// error in err's tree, preserving its message and original error chain.
// Nil, unrecognized and already classified errors pass through unchanged.
// Use it for errors returned directly by database/sql, such as [sql.Row.Scan].
func ClassifyError(err error) error {
	if err == nil {
		return nil
	}
	if kind := driverErrorKind(err); kind != nil && !errors.Is(err, kind) {
		return &classifiedError{error: err, kind: kind}
	}
	return err
}

func driverErrorKind(err error) error {
	for !nilBindingValue(err) {
		if classified, ok := err.(*classifiedError); ok {
			return classified.kind
		}
		if classify := loadErrorClassifier(reflect.TypeOf(err)); classify != nil {
			if kind := classify(err); kind != nil {
				return kind
			}
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			for _, cause := range joined.Unwrap() {
				if kind := driverErrorKind(cause); kind != nil {
					return kind
				}
			}
			return nil
		}
		err = errors.Unwrap(err)
	}
	return nil
}

// Executor is used to execute the sql statement. It does not imply ownership of
// the underlying database/connection; query and transaction helpers do not close
// a borrowed executor, even when it implements a Close method.
//
// Wrappers may implement Unwrap() [Executor] to expose their inner executor to
// [AsExecutor] and to [DB]'s transaction and close operations.
type Executor interface {
	PrepareContext(ctx context.Context, query string) (*sql.Stmt, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// TxBeginner is used to open a sql transaction.
type TxBeginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

var defaultExecutorInterceptor func(Executor) Executor

// SetDefaultExecutorInterceptor sets the interceptor applied by [Open],
// [DB.SetExecutor] (including [DB.WithExecutor]), and each builder's SetExecutor
// method ([SelectBuilder.SetExecutor], [InsertBuilder.SetExecutor],
// [UpdateBuilder.SetExecutor] and [DeleteBuilder.SetExecutor]).
// Passing nil disables interception (the default). Nil executors are skipped.
// Direct assignment to the embedded [Executor] field of [DB] bypasses this hook.
//
// The interceptor must return a usable executor and should preserve the original
// through Unwrap() [Executor]. It may receive an already wrapped executor; use
// [AsExecutor] to avoid installing the same middleware more than once.
// Automatically split INSERTs preserve [WrapExecutor] and *[DB] layers when
// starting a transaction. Other wrappers require a *[sql.Tx] exposed by Unwrap.
// Use WrapExecutor for logging/statistics that must also observe automatic
// transactions.
//
// Configure this global before concurrent use, or synchronize changes with all
// callers. Changes only affect subsequently attached executors. The interceptor
// and its returned executors must support the callers' concurrency requirements.
func SetDefaultExecutorInterceptor(interceptor func(Executor) Executor) {
	defaultExecutorInterceptor = interceptor
}

func interceptExecutor(e Executor) Executor {
	if e != nil && defaultExecutorInterceptor != nil {
		return defaultExecutorInterceptor(e)
	}
	return e
}

// AsExecutor returns the first value in e's wrapper chain assignable to T,
// starting with e itself and following Unwrap() [Executor]. T may be a concrete
// executor type, such as *[sql.DB], or a capability interface, such as [TxBeginner].
// If no value matches, it returns the zero value of T and false.
//
// Unwrap chains must be finite and acyclic. A matching typed nil is returned
// with true, just as with a type assertion. An outer capability implementation
// takes precedence over an inner one, including when its method returns an error.
func AsExecutor[T any](e Executor) (T, bool) {
	for e != nil {
		if value, ok := e.(T); ok {
			return value, true
		}

		wrapper, ok := e.(interface{ Unwrap() Executor })
		if !ok {
			break
		}

		e = wrapper.Unwrap()
	}

	var zero T
	return zero, false
}
