// SPDX-License-Identifier: MIT

package pgstore_test

import (
	"context"
	"fmt"
	"time"

	"github.com/abeta-dev/go-libs/idempotency/pgstore"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type exampleDB struct{}

func (exampleDB) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag("INSERT 1"), nil
}

func (exampleDB) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return nil }

func ExampleNew() {
	store, err := pgstore.New(
		exampleDB{},
		pgstore.WithLockTTL(30*time.Second),
		pgstore.WithResponseTTL(24*time.Hour),
		pgstore.WithTableName(pgstore.DefaultTableName),
	)
	if err != nil {
		panic(err)
	}

	exists, _, err := store.Lock(context.Background(), "order-key-1")
	if err != nil {
		panic(err)
	}
	fmt.Printf("exists: %v\n", exists)

	// Output:
	// exists: false
}
