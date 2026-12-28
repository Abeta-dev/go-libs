// SPDX-License-Identifier: MIT

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func countExecuted(prefix string) int {
	testDrv.mu.Lock()
	defer testDrv.mu.Unlock()
	n := 0
	for _, q := range testDrv.executed {
		if strings.HasPrefix(q, prefix) {
			n++
		}
	}
	return n
}

func TestOpen_AppliesPragmasOnEveryConnection(t *testing.T) {
	testDrv.reset()
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "a.db"), WithMaxOpenConns(3))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	// Hold three connections at once so the pool must open three.
	conns := make([]*sql.Conn, 0, 3)
	for range 3 {
		c, err := db.SQL().Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for _, c := range conns {
		_ = c.Close()
	}

	if got := countExecuted("PRAGMA busy_timeout"); got != 3 {
		t.Fatalf("busy_timeout applied %d times, want once per connection (3)", got)
	}
	if got := countExecuted("PRAGMA foreign_keys = ON"); got != 3 {
		t.Fatalf("foreign_keys applied %d times, want 3", got)
	}
	if db.SQL().Driver() != testDrv {
		t.Fatal("connector must report the underlying driver")
	}
}

func TestOpen_PragmaFailureFailsOpen(t *testing.T) {
	testDrv.reset()
	testDrv.mu.Lock()
	testDrv.failExecSub = "foreign_keys"
	testDrv.mu.Unlock()
	defer testDrv.reset()

	_, err := Open(context.Background(), filepath.Join(t.TempDir(), "b.db"))
	if err == nil || !strings.Contains(err.Error(), "apply PRAGMA foreign_keys") {
		t.Fatalf("err = %v, want pragma apply error", err)
	}
}

func TestOpen_ConnectErrorFailsOpen(t *testing.T) {
	testDrv.reset()
	testDrv.mu.Lock()
	testDrv.openErr = errors.New("disk gone")
	testDrv.mu.Unlock()
	defer testDrv.reset()

	if _, err := Open(context.Background(), filepath.Join(t.TempDir(), "c.db")); err == nil || !strings.Contains(err.Error(), "disk gone") {
		t.Fatalf("err = %v", err)
	}
}

func TestWrap_AppliesPragmasThroughPool(t *testing.T) {
	testDrv.reset()
	raw, err := sql.Open("sqlite", "wrap.db")
	if err != nil {
		t.Fatal(err)
	}
	db, err := Wrap(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if countExecuted("PRAGMA busy_timeout") != 1 {
		t.Fatal("Wrap should apply pragmas once")
	}

	testDrv.reset()
	testDrv.mu.Lock()
	testDrv.failExecSub = "busy_timeout"
	testDrv.mu.Unlock()
	defer testDrv.reset()
	raw2, _ := sql.Open("sqlite", "wrap2.db")
	defer func() { _ = raw2.Close() }()
	if _, err := Wrap(context.Background(), raw2); err == nil || !strings.Contains(err.Error(), "apply PRAGMA busy_timeout") {
		t.Fatalf("err = %v", err)
	}
}

func TestDB_ExecInsideImmediateTxDoesNotDeadlock(t *testing.T) {
	testDrv.reset()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "d.db")) // default pool: one connection
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	err = db.WithImmediateTx(ctx, func(txCtx context.Context, _ Querier) error {
		if _, err := db.ExecContext(txCtx, "INSERT INTO t VALUES (1)"); err != nil {
			return err
		}
		rows, err := db.QueryContext(txCtx, "SELECT 1")
		if err != nil {
			return err
		}
		_ = rows.Close()
		var one int
		return db.QueryRowContext(txCtx, "SELECT 1").Scan(&one)
	})
	if err != nil {
		t.Fatalf("db.ExecContext inside WithImmediateTx: %v", err)
	}

	// A context bound to the DB itself must not recurse.
	if _, err := db.ExecContext(WithQuerier(ctx, db), "SELECT 1"); err != nil {
		t.Fatal(err)
	}
}

// --- connector unit tests -------------------------------------------------

type ctxDriver struct {
	fakeSQLiteDriver
	connErr   error
	failAfter int // fail OpenConnector after this many successful calls (0 = never)
	calls     int
}

func (d *ctxDriver) OpenConnector(dsn string) (driver.Connector, error) {
	d.mu.Lock()
	d.calls++
	n := d.calls
	d.mu.Unlock()
	if d.connErr != nil && n > d.failAfter {
		return nil, d.connErr
	}
	return ctxConnector{d: d, dsn: dsn}, nil
}

type ctxConnector struct {
	d      *ctxDriver
	dsn    string
	closed *bool
}

func (c ctxConnector) Connect(context.Context) (driver.Conn, error) { return c.d.Open(c.dsn) }
func (c ctxConnector) Driver() driver.Driver                        { return c.d }
func (c ctxConnector) Close() error {
	if c.closed != nil {
		*c.closed = true
	}
	return nil
}

var ctxErrDrv = &ctxDriver{connErr: errors.New("bad dsn"), failAfter: 1}

func init() {
	sql.Register("sqlite_ctx_ok", &ctxDriver{})
	// sql.Open itself calls OpenConnector once; fail the second call made by Open.
	sql.Register("sqlite_ctx_err", ctxErrDrv)
}

func TestOpen_UsesDriverContextConnector(t *testing.T) {
	ctxErrDrv.mu.Lock()
	ctxErrDrv.calls = 0
	ctxErrDrv.mu.Unlock()
	db, err := Open(context.Background(), filepath.Join(t.TempDir(), "e.db"), WithDriver("sqlite_ctx_ok"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	closed := false
	pc := &pragmaConnector{base: ctxConnector{closed: &closed}}
	if err := pc.Close(); err != nil || !closed {
		t.Fatalf("pragmaConnector.Close did not forward to io.Closer: err=%v closed=%v", err, closed)
	}

	if _, err := Open(context.Background(), filepath.Join(t.TempDir(), "f.db"), WithDriver("sqlite_ctx_err")); err == nil || !strings.Contains(err.Error(), "open connector: bad dsn") {
		t.Fatalf("err = %v", err)
	}
}

type skipConn struct {
	prepareErr error
	stmt       driver.Stmt
}

func (c *skipConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, driver.ErrSkip
}
func (c *skipConn) Prepare(string) (driver.Stmt, error) { return c.stmt, c.prepareErr }
func (c *skipConn) Close() error                        { return nil }
func (c *skipConn) Begin() (driver.Tx, error)           { return nil, errors.New("no tx") }

type plainStmt struct{}

func (plainStmt) Close() error  { return nil }
func (plainStmt) NumInput() int { return 0 }
func (plainStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, errors.New("deprecated Exec must not be used")
}
func (plainStmt) Query([]driver.Value) (driver.Rows, error) { return nil, errors.New("no") }

type ctxStmt struct {
	plainStmt
	ran *bool
}

func (s ctxStmt) ExecContext(context.Context, []driver.NamedValue) (driver.Result, error) {
	*s.ran = true
	return driver.RowsAffected(0), nil
}

type prepareCtxConn struct {
	skipConn
	prepCtxCalled bool
}

func (c *prepareCtxConn) PrepareContext(context.Context, string) (driver.Stmt, error) {
	c.prepCtxCalled = true
	return c.stmt, c.prepareErr
}

func TestExecOnConn_FallbackPaths(t *testing.T) {
	ctx := context.Background()

	ran := false
	if err := execOnConn(ctx, &skipConn{stmt: ctxStmt{ran: &ran}}, "PRAGMA x"); err != nil || !ran {
		t.Fatalf("ErrSkip should fall back to a prepared statement: err=%v ran=%v", err, ran)
	}
	ranCtx := false
	pcc := &prepareCtxConn{skipConn: skipConn{stmt: ctxStmt{ran: &ranCtx}}}
	if err := execOnConn(ctx, pcc, "PRAGMA x"); err != nil || !ranCtx || !pcc.prepCtxCalled {
		t.Fatalf("ConnPrepareContext should be preferred: err=%v ran=%v prepCtx=%v", err, ranCtx, pcc.prepCtxCalled)
	}
	if err := execOnConn(ctx, &skipConn{prepareErr: errors.New("prep boom")}, "PRAGMA x"); err == nil || err.Error() != "prep boom" {
		t.Fatalf("err = %v", err)
	}
	if err := execOnConn(ctx, &skipConn{stmt: plainStmt{}}, "PRAGMA x"); err == nil || !strings.Contains(err.Error(), "does not support ExecContext") {
		t.Fatalf("err = %v", err)
	}
}
