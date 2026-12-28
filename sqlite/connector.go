// SPDX-License-Identifier: MIT

package sqlite

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
)

// pragmaConnector wraps a driver.Connector so every new pooled connection runs
// the configured PRAGMAs before database/sql hands it out. busy_timeout,
// foreign_keys, temp_store, cache_size and synchronous are per-connection
// settings in SQLite, so applying them once through the pool left any extra
// connection without them.
type pragmaConnector struct {
	base    driver.Connector
	pragmas []string
}

// dsnConnector adapts a driver that does not implement driver.DriverContext.
type dsnConnector struct {
	drv driver.Driver
	dsn string
}

func (c dsnConnector) Connect(context.Context) (driver.Conn, error) { return c.drv.Open(c.dsn) }
func (c dsnConnector) Driver() driver.Driver                        { return c.drv }

func newPragmaConnector(drv driver.Driver, dsn string, pragmas []string) (*pragmaConnector, error) {
	var base driver.Connector = dsnConnector{drv: drv, dsn: dsn}
	if dc, ok := drv.(driver.DriverContext); ok {
		c, err := dc.OpenConnector(dsn)
		if err != nil {
			return nil, fmt.Errorf("sqlite: open connector: %w", err)
		}
		base = c
	}
	return &pragmaConnector{base: base, pragmas: pragmas}, nil
}

func (c *pragmaConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, err
	}
	for _, stmt := range c.pragmas {
		if err := execOnConn(ctx, conn, stmt); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("sqlite: apply %s: %w", stmt, err)
		}
	}
	return conn, nil
}

func (c *pragmaConnector) Driver() driver.Driver { return c.base.Driver() }

// Close forwards io.Closer cleanup to the underlying driver.Connector when supported,
// matching database/sql.DB.Close semantics.
func (c *pragmaConnector) Close() error {
	if cl, ok := c.base.(io.Closer); ok {
		return cl.Close()
	}
	return nil
}

func execOnConn(ctx context.Context, conn driver.Conn, query string) error {
	if ex, ok := conn.(driver.ExecerContext); ok {
		_, err := ex.ExecContext(ctx, query, nil)
		if !errors.Is(err, driver.ErrSkip) {
			return err
		}
	}
	var (
		stmt driver.Stmt
		err  error
	)
	if pc, ok := conn.(driver.ConnPrepareContext); ok {
		stmt, err = pc.PrepareContext(ctx, query)
	} else {
		stmt, err = conn.Prepare(query)
	}
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	sx, ok := stmt.(driver.StmtExecContext)
	if !ok {
		return errors.New("driver statement does not support ExecContext")
	}
	_, err = sx.ExecContext(ctx, nil)
	return err
}
