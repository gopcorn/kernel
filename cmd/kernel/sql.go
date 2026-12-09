// cmd/kernel/sql.go

package main

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	kernelv1 "github.com/gopcorn/kernel/proto/kernelv1"
	"github.com/gopcorn/kernel/proto/limits"
	"github.com/gopcorn/kernel/proto/sqlvalue"
	"github.com/gopcorn/kernel/sdk"
)

// maxSQLRows is the most rows one Query sends to a features process. The rows
// go in one message, so a larger result must be paged with LIMIT.
const maxSQLRows = 10000

var errNoSQL = errors.New("this storage has no SQL (use Postgres, MariaDB or SQLite)")

func sqlArgs(in *kernelv1.SqlStatement) ([]any, error) {
	args := make([]any, len(in.GetArgs()))
	for i, a := range in.GetArgs() {
		args[i] = sqlvalue.Decode(a)
	}
	return args, nil
}

// sqlExec runs one statement on the transaction's own connection.
func sqlExec(ctx context.Context, tx sdk.Tx, in *kernelv1.SqlStatement) (int64, error) {
	db, ok := tx.(sdk.SQL)
	if !ok {
		return 0, errNoSQL
	}
	args, err := sqlArgs(in)
	if err != nil {
		return 0, err
	}
	return db.Exec(ctx, in.GetQuery(), args...)
}

// sqlQuery runs one query and reads all of its rows.
func sqlQuery(ctx context.Context, tx sdk.Tx, in *kernelv1.SqlStatement) ([]string, []*kernelv1.SqlRow, error) {
	db, ok := tx.(sdk.SQL)
	if !ok {
		return nil, nil, errNoSQL
	}
	args, err := sqlArgs(in)
	if err != nil {
		return nil, nil, err
	}
	rows, err := db.Query(ctx, in.GetQuery(), args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	cr, ok := rows.(sdk.ColumnRows)
	if !ok {
		return nil, nil, errors.New("this storage cannot send rows to a features process")
	}
	cols, err := cr.Columns()
	if err != nil {
		return nil, nil, err
	}
	var out []*kernelv1.SqlRow
	size := 0
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		if len(out) >= maxSQLRows {
			return nil, nil, fmt.Errorf("the query returned more than %d rows; use LIMIT", maxSQLRows)
		}
		row := &kernelv1.SqlRow{}
		for _, v := range vals {
			m, err := sqlvalue.Encode(sqlvalue.Normalize(v))
			if err != nil {
				return nil, nil, err
			}
			row.Values = append(row.Values, m)
		}
		if size += proto.Size(row); size > limits.MaxQueryBytes {
			return nil, nil, fmt.Errorf("the result is larger than %d MiB (%d rows so far); use LIMIT and read it in pages", limits.MaxQueryBytes>>20, len(out)+1)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return cols, out, nil
}
