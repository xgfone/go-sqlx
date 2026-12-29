// Copyright 2026 xgfone
// SPDX-License-Identifier: Apache-2.0

package sqlx

import (
	"strings"

	"github.com/xgfone/go-sqlx/dialect"
)

// Dialect is the SQL rendering and connection configuration contract defined
// by package [dialect].
type Dialect = dialect.Dialect

func resolveDialect(d Dialect) Dialect {
	if d != nil {
		return d
	}

	return dialect.Default()
}

func quotePath(d Dialect, name string) string {
	if name == "*" {
		return name
	}

	if !strings.Contains(name, ".") {
		return d.QuoteIdent(name)
	}

	var buf strings.Builder
	buf.Grow(quotedPathSize(name))
	writeQuotedPath(&buf, d, name)
	return buf.String()
}

// quotedPathSize estimates space for names quoted with one delimiter per side.
// Escaped delimiters and custom dialects may require the builder to grow again.
func quotedPathSize(name string) int {
	return len(name) + 2*(strings.Count(name, ".")+1)
}

func writeQuotedPath[C ~string](buf *strings.Builder, d Dialect, path C) {
	kind := pathExpression
	if _, ok := any(path).(Column); ok {
		kind = columnPathExpression
	}
	writePath(buf, d, string(path), kind)
}

// Explicit references quote a trailing "*" even when the path has no marker.
func writePath(buf *strings.Builder, d Dialect, name string, kind expressionKind) {
	for {
		// Only Column may mark the remaining path as a single identifier.
		if kind != pathExpression {
			tail, ok := strings.CutPrefix(name, columnIdentPrefix)
			if ok && needsIdentPrefix(tail) {
				dialect.WriteIdent(buf, d, tail)
				return
			}
		}

		part, rest, more := strings.Cut(name, ".")
		if part == "*" && !more && kind != columnRefExpression {
			_ = buf.WriteByte('*')
		} else {
			dialect.WriteIdent(buf, d, part)
		}

		if !more {
			return
		}

		_ = buf.WriteByte('.')
		name = rest
	}
}

// Write literal identifier names, not dotted paths or SQL expressions.
func writeIdentifiers(buf *strings.Builder, ctx *BuildContext, names []string) {
	for i, name := range names {
		if i > 0 {
			_, _ = buf.WriteString(", ")
		}
		dialect.WriteIdent(buf, ctx.Dialect(), name)
	}
}
