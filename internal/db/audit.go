package db

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"9router/proxy/internal/audit"
)

// AuditTenant is the single tenant the audit log uses: 9router-go is a
// single-tenant gateway, and the column exists so the row shape (and the hash
// chain over it) matches the upstream contract a SIEM importer knows.
const AuditTenant = "default"

// AuditRepo is the storage half of the audit trail. It wraps *Repo (which
// owns the handle) and satisfies the audit package's store interfaces, so the
// recorder and Verify depend on the small interfaces rather than the whole
// repository.
type AuditRepo struct {
	db *sql.DB
}

func (r *Repo) Audit() *AuditRepo { return &AuditRepo{db: r.db} }

const auditColumns = `id, tenant_id, actor, actor_type, action, target, resource_type,
	outcome, severity, client_ip, user_agent, http_method, http_route, status_code,
	request_id, trace_id, span_id, detail, chain_id, chain_seq, prev_hash, hash, created_at`

func auditArgs(e audit.Entry) []any {
	return []any{
		e.ID, e.TenantID, e.Actor, e.ActorType, e.Action, e.Target, e.ResourceType,
		e.Outcome, e.Severity, e.ClientIP, e.UserAgent, e.HTTPMethod, e.HTTPRoute,
		e.StatusCode, e.RequestID, e.TraceID, e.SpanID, e.Detail, e.ChainID,
		e.ChainSeq, e.PrevHash, e.Hash, e.CreatedAt.UnixMicro(),
	}
}

const auditInsert = `INSERT INTO audit_log (` +
	`id, tenant_id, actor, actor_type, action, target, resource_type, outcome,
	 severity, client_ip, user_agent, http_method, http_route, status_code,
	 request_id, trace_id, span_id, detail, chain_id, chain_seq, prev_hash, hash,
	 created_at)
	 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`

func scanAuditRow(row interface{ Scan(...any) error }, e *audit.Entry) error {
	var createdAtMicro int64
	err := row.Scan(
		&e.ID, &e.TenantID, &e.Actor, &e.ActorType, &e.Action, &e.Target,
		&e.ResourceType, &e.Outcome, &e.Severity, &e.ClientIP, &e.UserAgent,
		&e.HTTPMethod, &e.HTTPRoute, &e.StatusCode, &e.RequestID, &e.TraceID,
		&e.SpanID, &e.Detail, &e.ChainID, &e.ChainSeq, &e.PrevHash, &e.Hash,
		&createdAtMicro,
	)
	if err != nil {
		return err
	}
	e.CreatedAt = time.UnixMicro(createdAtMicro).UTC()
	return nil
}

func (r *AuditRepo) BatchInsert(ctx context.Context, entries []audit.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("audit: begin batch insert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, auditInsert)
	if err != nil {
		return fmt.Errorf("audit: prepare batch insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, e := range entries {
		if _, err := stmt.ExecContext(ctx, auditArgs(e)...); err != nil {
			return fmt.Errorf("audit: batch insert: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("audit: commit batch insert: %w", err)
	}
	return nil
}

// AuditFilter narrows audit queries. Empty fields are ignored.
type AuditFilter struct {
	// Action matches exactly, as a dotted prefix when it ends in ".*", or as
	// a prefix when it ends in "*".
	Action string
	// Actions matches any of the listed action patterns (OR).
	Actions []string
	// ExcludeActions omits rows matching any of the listed action patterns.
	ExcludeActions []string
	Actor          string
	Outcome        string
	ResourceType   string
	Target         string
	// ClientIP matches exactly, or as a prefix when ending in "*", ".", or ":".
	ClientIP string
	// Method matches http_method exactly (uppercased).
	Method string
	// StatusCode matches status_code exactly when > 0.
	StatusCode int
	// StatusClass matches [class*100, (class+1)*100) when in 1..5.
	StatusClass int
	// Route is a substring match over http_route.
	Route string
	// Query is a substring over action, target, actor, route, client IP,
	// user agent, and request ID.
	Query string
	Since time.Time
	Until time.Time
	// BeforeTime/BeforeID continue a newest-first page after the last row of
	// the previous page.
	BeforeTime time.Time
	BeforeID   string
	Limit      int
}

const maxAuditActionPatterns = 16

func actionMatchClause(likeOp, val string) (string, string) {
	if prefix, ok := strings.CutSuffix(val, ".*"); ok {
		return `action ` + likeOp + ` ? ESCAPE '\'`, escapeLike(prefix) + ".%"
	}
	if prefix, ok := strings.CutSuffix(val, "*"); ok {
		return `action ` + likeOp + ` ? ESCAPE '\'`, escapeLike(prefix) + "%"
	}
	return "action = ?", val
}

func escapeLike(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(s)
}

func (r *AuditRepo) likeOperator() string {
	if engineOf(r.db) == EnginePostgres {
		return "ILIKE"
	}
	return "LIKE"
}

func (r *AuditRepo) List(ctx context.Context, f AuditFilter) ([]audit.Entry, error) {
	likeOp := r.likeOperator()
	clauses := []string{"tenant_id = ?"}
	args := []any{AuditTenant}
	if f.Action != "" {
		clause, arg := actionMatchClause(likeOp, f.Action)
		clauses = append(clauses, clause)
		args = append(args, arg)
	}
	if len(f.Actions) > 0 {
		items := f.Actions
		if len(items) > maxAuditActionPatterns {
			items = items[:maxAuditActionPatterns]
		}
		var orParts []string
		for _, a := range items {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			clause, arg := actionMatchClause(likeOp, a)
			orParts = append(orParts, clause)
			args = append(args, arg)
		}
		if len(orParts) > 0 {
			clauses = append(clauses, "("+strings.Join(orParts, " OR ")+")")
		}
	}
	if len(f.ExcludeActions) > 0 {
		items := f.ExcludeActions
		if len(items) > maxAuditActionPatterns {
			items = items[:maxAuditActionPatterns]
		}
		var exParts []string
		for _, a := range items {
			a = strings.TrimSpace(a)
			if a == "" {
				continue
			}
			clause, arg := actionMatchClause(likeOp, a)
			exParts = append(exParts, clause)
			args = append(args, arg)
		}
		if len(exParts) > 0 {
			clauses = append(clauses, "NOT ("+strings.Join(exParts, " OR ")+")")
		}
	}
	for _, c := range []struct{ col, val string }{
		{"actor", f.Actor}, {"outcome", f.Outcome}, {"resource_type", f.ResourceType}, {"target", f.Target},
	} {
		if c.val != "" {
			clauses = append(clauses, c.col+" = ?")
			args = append(args, c.val)
		}
	}
	if f.ClientIP != "" {
		if prefix, ok := strings.CutSuffix(f.ClientIP, "*"); ok {
			clauses = append(clauses, `client_ip `+likeOp+` ? ESCAPE '\'`)
			args = append(args, escapeLike(prefix)+"%")
		} else if strings.HasSuffix(f.ClientIP, ".") || strings.HasSuffix(f.ClientIP, ":") {
			clauses = append(clauses, `client_ip `+likeOp+` ? ESCAPE '\'`)
			args = append(args, escapeLike(f.ClientIP)+"%")
		} else {
			clauses = append(clauses, "client_ip = ?")
			args = append(args, f.ClientIP)
		}
	}
	if f.Method != "" {
		clauses = append(clauses, "http_method = ?")
		args = append(args, strings.ToUpper(f.Method))
	}
	if f.StatusCode > 0 {
		clauses = append(clauses, "status_code = ?")
		args = append(args, f.StatusCode)
	} else if f.StatusClass >= 1 && f.StatusClass <= 5 {
		clauses = append(clauses, "status_code >= ? AND status_code < ?")
		args = append(args, f.StatusClass*100, (f.StatusClass+1)*100)
	}
	if f.Route != "" {
		clauses = append(clauses, `http_route `+likeOp+` ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(f.Route)+"%")
	}
	if f.Query != "" {
		like := "%" + escapeLike(f.Query) + "%"
		clauses = append(clauses, `(action `+likeOp+` ? ESCAPE '\' OR target `+likeOp+` ? ESCAPE '\' OR actor `+likeOp+` ? ESCAPE '\'
			OR http_route `+likeOp+` ? ESCAPE '\' OR client_ip `+likeOp+` ? ESCAPE '\'
			OR user_agent `+likeOp+` ? ESCAPE '\' OR request_id `+likeOp+` ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like, like, like)
	}
	if !f.Since.IsZero() {
		clauses = append(clauses, "created_at >= ?")
		args = append(args, f.Since.UnixMicro())
	}
	if !f.Until.IsZero() {
		clauses = append(clauses, "created_at < ?")
		args = append(args, f.Until.UnixMicro())
	}
	if !f.BeforeTime.IsZero() {
		ts := f.BeforeTime.UnixMicro()
		clauses = append(clauses, "(created_at < ? OR (created_at = ? AND id < ?))")
		args = append(args, ts, ts, f.BeforeID)
	}
	limit := f.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	q := `SELECT ` + auditColumns + ` FROM audit_log WHERE ` + strings.Join(clauses, " AND ") +
		` ORDER BY created_at DESC, id DESC LIMIT ` + strconv.Itoa(limit)
	return r.query(ctx, q, args...)
}

func (r *AuditRepo) Chain(ctx context.Context, chainID string, afterSeq int64, limit int) ([]audit.Entry, error) {
	if limit <= 0 {
		limit = 1000
	}
	q := `SELECT ` + auditColumns + ` FROM audit_log WHERE chain_id = ? AND chain_seq > ?
		ORDER BY chain_seq LIMIT ` + strconv.Itoa(limit)
	return r.query(ctx, q, chainID, afterSeq)
}

func (r *AuditRepo) ChainIDs(ctx context.Context) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT chain_id FROM audit_log WHERE chain_id <> ''`)
	if err != nil {
		return nil, fmt.Errorf("audit: list chains: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("audit: list chains: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// UnlinkedCount reports rows in audit_log with an empty chain_id so Verify can
// detect unsigned rows injected alongside active chains.
func (r *AuditRepo) UnlinkedCount(ctx context.Context) (int64, error) {
	var count int64
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE chain_id = ''`).Scan(&count); err != nil {
		return 0, fmt.Errorf("audit: count unlinked rows: %w", err)
	}
	return count, nil
}

func (r *AuditRepo) DeleteOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	if ctx == nil {
		return 0, fmt.Errorf("audit: delete old: nil context")
	}
	removed := int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return removed, fmt.Errorf("audit: delete old: %w", err)
		}
		res, err := r.db.ExecContext(ctx, `DELETE FROM audit_log WHERE id IN (
			SELECT id FROM audit_log WHERE created_at < ? LIMIT ?
		)`, cutoff.UnixMicro(), retentionChunkSize)
		if err != nil {
			return removed, fmt.Errorf("audit: delete old: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return removed, fmt.Errorf("audit: read deleted count: %w", err)
		}
		removed += affected
		if affected < int64(retentionChunkSize) {
			return removed, nil
		}
	}
}

func (r *AuditRepo) query(ctx context.Context, q string, args ...any) ([]audit.Entry, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("audit: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []audit.Entry
	for rows.Next() {
		var e audit.Entry
		if err := scanAuditRow(rows, &e); err != nil {
			return nil, fmt.Errorf("audit: list: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AuditIPSummary aggregates audit_log activity per client IP within a window.
type AuditIPSummary struct {
	ClientIP  string    `json:"clientIp"`
	Total     int64     `json:"total"`
	Logins    int64     `json:"logins"`
	Denied    int64     `json:"denied"`
	UserAgent string    `json:"userAgent"`
	LastSeen  time.Time `json:"lastSeen"`
}

// SummarizeByIP aggregates audit_log rows per client_ip since the given time.
// Uses idx_audit_log_ts (created_at) and returns newest-seen IPs first.
func (r *AuditRepo) SummarizeByIP(ctx context.Context, since time.Time, limit int) ([]AuditIPSummary, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var sinceMicro int64
	if !since.IsZero() {
		sinceMicro = since.UnixMicro()
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT client_ip,
		       COUNT(*) AS total,
		       SUM(CASE WHEN action = 'auth.login' AND outcome = 'success' THEN 1 ELSE 0 END) AS logins,
		       SUM(CASE WHEN outcome = 'denied' OR status_code IN (401, 403) THEN 1 ELSE 0 END) AS denied,
		       MAX(created_at) AS last_seen,
		       COALESCE(MAX(CASE WHEN user_agent <> '' THEN user_agent ELSE NULL END), '') AS user_agent
		FROM audit_log
		WHERE tenant_id = ? AND created_at >= ? AND client_ip <> ''
		GROUP BY client_ip
		ORDER BY last_seen DESC
		LIMIT ?`, AuditTenant, sinceMicro, limit)
	if err != nil {
		return nil, fmt.Errorf("audit: summarize by ip: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]AuditIPSummary, 0)
	for rows.Next() {
		var row AuditIPSummary
		var lastMicro int64
		if err := rows.Scan(&row.ClientIP, &row.Total, &row.Logins, &row.Denied, &lastMicro, &row.UserAgent); err != nil {
			return nil, fmt.Errorf("audit: summarize by ip scan: %w", err)
		}
		row.LastSeen = time.UnixMicro(lastMicro).UTC()
		out = append(out, row)
	}
	return out, rows.Err()
}
