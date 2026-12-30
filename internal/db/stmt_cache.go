package db

import (
	"context"
	"database/sql/driver"
	"sync"
)

var maxCachedStmts = 256

// stmtCacheConnector wraps the modernc.org/sqlite driver so each connection
// prepares a given statement once on the one-shot paths and reuses the
// handle. database/sql does not cache statements itself: with a driver that
// implements QueryerContext (modernc does), every db.Query/db.Exec reaches
// conn.QueryContext, which runs sqlite3_prepare_v2 on the query text and
// finalizes it again after the call — a full parse per statement per
// request. pprof on the request path put _sqlite3Parser/_sqlite3VdbeExec at
// ~15% of samples for exactly this reason. The cache removes the parse from
// every repeat call.
//
// Only the one-shot QueryContext/ExecContext paths are cached. The explicit
// Prepare/PrepareContext path is deliberately NOT cached: a *sql.Stmt handed
// out by db.Prepare keeps its driver handle live until the caller closes it,
// so an eviction pass that finalized cached handles could pull the handle out
// from under a live *sql.Stmt (nil-pointer panic in modernc). database/sql
// already reuses one driver stmt per connection for a *sql.Stmt, so leaving
// Prepare uncached costs nothing relative to upstream.
type stmtCacheConnector struct {
	inner  driver.Driver
	dsn    string
	epochs *TableEpochs
}

func (c *stmtCacheConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.inner.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &stmtCacheConn{
		inner:  conn,
		stmts:  make(map[string]cachedStmt),
		epochs: c.epochs,
	}, nil
}

func (c *stmtCacheConnector) Driver() driver.Driver { return c.inner }

type cachedStmt struct {
	stmt driver.Stmt
	mask tableMask
}

type stmtCacheConn struct {
	inner  driver.Conn
	epochs *TableEpochs
	mu     sync.Mutex
	stmts  map[string]cachedStmt
	inTx   bool
	txMask tableMask
}

func (c *stmtCacheConn) recordWrite(mask tableMask) {
	if c.epochs == nil || mask == 0 {
		return
	}
	c.mu.Lock()
	inTx := c.inTx
	if inTx {
		c.txMask |= mask
	}
	c.mu.Unlock()
	if !inTx {
		c.epochs.bump(mask)
	}
}

func (c *stmtCacheConn) cached(ctx context.Context, query string) (cachedStmt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.stmts[query]; ok {
		return s, nil
	}
	var (
		s   driver.Stmt
		err error
	)
	if pc, ok := c.inner.(driver.ConnPrepareContext); ok {
		s, err = pc.PrepareContext(ctx, query)
	} else {
		s, err = c.inner.Prepare(query)
	}
	if err != nil {
		return cachedStmt{}, err
	}
	if len(c.stmts) >= maxCachedStmts {
		for _, old := range c.stmts {
			_ = old.stmt.Close()
		}
		c.stmts = make(map[string]cachedStmt, maxCachedStmts)
	}
	entry := cachedStmt{stmt: s}
	if c.epochs != nil {
		entry.mask = classifyWriteMask(query)
	}
	c.stmts[query] = entry
	return entry, nil
}

func (c *stmtCacheConn) wrapPrepared(query string, s driver.Stmt) driver.Stmt {
	if c.epochs == nil || s == nil {
		return s
	}
	mask := classifyWriteMask(query)
	if mask == 0 {
		return s
	}
	return &epochStmt{inner: s, conn: c, mask: mask}
}

func (c *stmtCacheConn) Prepare(query string) (driver.Stmt, error) {
	s, err := c.inner.Prepare(query)
	if err != nil {
		return nil, err
	}
	return c.wrapPrepared(query, s), nil
}

func (c *stmtCacheConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	var (
		s   driver.Stmt
		err error
	)
	if pc, ok := c.inner.(driver.ConnPrepareContext); ok {
		s, err = pc.PrepareContext(ctx, query)
	} else {
		s, err = c.inner.Prepare(query)
	}
	if err != nil {
		return nil, err
	}
	return c.wrapPrepared(query, s), nil
}

func (c *stmtCacheConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	entry, err := c.cached(ctx, query)
	if err != nil {
		return nil, err
	}
	if qc, ok := entry.stmt.(driver.StmtQueryContext); ok {
		return qc.QueryContext(ctx, args)
	}
	return queryFallback(entry.stmt, args)
}

func (c *stmtCacheConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	entry, err := c.cached(ctx, query)
	if err != nil {
		return nil, err
	}
	var res driver.Result
	if ec, ok := entry.stmt.(driver.StmtExecContext); ok {
		res, err = ec.ExecContext(ctx, args)
	} else {
		res, err = execFallback(entry.stmt, args)
	}
	if err == nil && entry.mask != 0 {
		c.recordWrite(entry.mask)
	}
	return res, err
}

type epochStmt struct {
	inner driver.Stmt
	conn  *stmtCacheConn
	mask  tableMask
}

func (s *epochStmt) Close() error  { return s.inner.Close() }
func (s *epochStmt) NumInput() int { return s.inner.NumInput() }

//nolint:staticcheck
func (s *epochStmt) Exec(args []driver.Value) (driver.Result, error) {
	res, err := s.inner.Exec(args)
	if err == nil {
		s.conn.recordWrite(s.mask)
	}
	return res, err
}

//nolint:staticcheck
func (s *epochStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.inner.Query(args)
}

func (s *epochStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	var (
		res driver.Result
		err error
	)
	if ec, ok := s.inner.(driver.StmtExecContext); ok {
		res, err = ec.ExecContext(ctx, args)
	} else {
		res, err = execFallback(s.inner, args)
	}
	if err == nil {
		s.conn.recordWrite(s.mask)
	}
	return res, err
}

func (s *epochStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if qc, ok := s.inner.(driver.StmtQueryContext); ok {
		return qc.QueryContext(ctx, args)
	}
	return queryFallback(s.inner, args)
}

type epochTx struct {
	inner driver.Tx
	conn  *stmtCacheConn
}

func (t *epochTx) Commit() error {
	err := t.inner.Commit()
	t.conn.mu.Lock()
	mask := t.conn.txMask
	t.conn.inTx = false
	t.conn.txMask = 0
	t.conn.mu.Unlock()
	if err == nil && mask != 0 {
		t.conn.epochs.bump(mask)
	}
	return err
}

func (t *epochTx) Rollback() error {
	err := t.inner.Rollback()
	t.conn.mu.Lock()
	t.conn.inTx = false
	t.conn.txMask = 0
	t.conn.mu.Unlock()
	return err
}

// namedToValues converts NamedValue args for drivers whose statements do not
// implement the Context interfaces — the same conversion database/sql
// applies on the deprecated path.
func namedToValues(args []driver.NamedValue) []driver.Value {
	vals := make([]driver.Value, len(args))
	for i, a := range args {
		v, err := driver.DefaultParameterConverter.ConvertValue(a.Value)
		if err != nil {
			vals[i] = a.Value
		} else {
			vals[i] = v
		}
	}
	return vals
}

// queryFallback and execFallback are the deprecated Stmt.Query/Stmt.Exec
// calls for statements that do not implement the Context interfaces;
// database/sql does not treat ErrSkip as a fallback at the statement level.
//
//nolint:staticcheck
func queryFallback(s driver.Stmt, args []driver.NamedValue) (driver.Rows, error) {
	return s.Query(namedToValues(args))
}

//nolint:staticcheck
func execFallback(s driver.Stmt, args []driver.NamedValue) (driver.Result, error) {
	return s.Exec(namedToValues(args))
}

func (c *stmtCacheConn) ResetSession(ctx context.Context) error {
	if rs, ok := c.inner.(driver.SessionResetter); ok {
		return rs.ResetSession(ctx)
	}
	return nil
}

func (c *stmtCacheConn) IsValid() bool {
	if v, ok := c.inner.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

func (c *stmtCacheConn) Ping(ctx context.Context) error {
	if p, ok := c.inner.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *stmtCacheConn) Close() error {
	c.mu.Lock()
	stmts := c.stmts
	c.stmts = nil
	c.inTx = false
	c.txMask = 0
	c.mu.Unlock()
	for _, s := range stmts {
		_ = s.stmt.Close()
	}
	return c.inner.Close()
}

// Begin delegates to the wrapped driver's Begin. staticcheck flags it as
// deprecated, but the database/sql contract requires it when the inner
// driver does not implement ConnBeginTx; the type assertion in BeginTx
// handles that case.
//
//nolint:staticcheck
func (c *stmtCacheConn) Begin() (driver.Tx, error) {
	tx, err := c.inner.Begin()
	if err != nil {
		return nil, err
	}
	if c.epochs == nil {
		return tx, nil
	}
	c.mu.Lock()
	c.inTx = true
	c.txMask = 0
	c.mu.Unlock()
	return &epochTx{inner: tx, conn: c}, nil
}

func (c *stmtCacheConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	var (
		tx  driver.Tx
		err error
	)
	if bt, ok := c.inner.(driver.ConnBeginTx); ok {
		tx, err = bt.BeginTx(ctx, opts)
	} else {
		tx, err = c.inner.Begin()
	}
	if err != nil {
		return nil, err
	}
	if c.epochs == nil {
		return tx, nil
	}
	c.mu.Lock()
	c.inTx = true
	c.txMask = 0
	c.mu.Unlock()
	return &epochTx{inner: tx, conn: c}, nil
}
