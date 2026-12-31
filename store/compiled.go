package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Easy5GCore/EasyCore-MMTel/simservs"
)

// execer is a transaction or a pool.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// compileRow rebuilds the compiled row of one subscriber from the stored
// document, inside the caller's transaction. A document that does not
// parse leaves no compiled row (readers then parse it, as before).
func compileRow(ctx context.Context, q execer, imsi string) error {
	var doc, etag, msisdn string
	var version int
	var dnd bool
	err := q.QueryRowContext(ctx, `SELECT doc, etag, version, dnd, msisdn FROM services WHERE imsi = ?`, imsi).Scan(&doc, &etag, &version, &dnd, &msisdn)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = q.ExecContext(ctx, `DELETE FROM services_compiled WHERE imsi = ?`, imsi)
		return err
	}
	if err != nil {
		return err
	}
	c, err := simservs.Compile([]byte(doc))
	if err != nil {
		_, derr := q.ExecContext(ctx, `DELETE FROM services_compiled WHERE imsi = ?`, imsi)
		if derr != nil {
			return derr
		}
		return errCompile{err}
	}
	eng, err := c.EngineJSON()
	if err != nil {
		return err
	}
	uns, err := c.UnsupportedJSON()
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO services_compiled
		(imsi, version, etag, format, msisdn, dnd, cfu_on, cfu_target, cfb_on, cfb_target, cfnry_on, cfnry_target, cfnrc_on, cfnrc_target,
		 cfnl_on, cfnl_target, no_reply_s, icb_on, ocb_on, acr_on, oir_restricted, oip_on, tip_on, tir_on, cw_on,
		 unsupported_count, unsupported_json, engine_json, compiled_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?, CURRENT_TIMESTAMP(6))
		ON DUPLICATE KEY UPDATE version=VALUES(version), etag=VALUES(etag), format=VALUES(format), msisdn=VALUES(msisdn), dnd=VALUES(dnd),
		 cfu_on=VALUES(cfu_on), cfu_target=VALUES(cfu_target), cfb_on=VALUES(cfb_on), cfb_target=VALUES(cfb_target),
		 cfnry_on=VALUES(cfnry_on), cfnry_target=VALUES(cfnry_target), cfnrc_on=VALUES(cfnrc_on), cfnrc_target=VALUES(cfnrc_target),
		 cfnl_on=VALUES(cfnl_on), cfnl_target=VALUES(cfnl_target), no_reply_s=VALUES(no_reply_s), icb_on=VALUES(icb_on),
		 ocb_on=VALUES(ocb_on), acr_on=VALUES(acr_on), oir_restricted=VALUES(oir_restricted), oip_on=VALUES(oip_on),
		 tip_on=VALUES(tip_on), tir_on=VALUES(tir_on), cw_on=VALUES(cw_on), unsupported_count=VALUES(unsupported_count),
		 unsupported_json=VALUES(unsupported_json), engine_json=VALUES(engine_json), compiled_at=VALUES(compiled_at)`,
		imsi, version, etag, simservs.CompiledFormat, msisdn, dnd,
		c.CFU.On, trunc(c.CFU.Target, 255), c.CFB.On, trunc(c.CFB.Target, 255), c.CFNRy.On, trunc(c.CFNRy.Target, 255),
		c.CFNRc.On, trunc(c.CFNRc.Target, 255), c.CFNL.On, trunc(c.CFNL.Target, 255), c.NoReplyS,
		c.ICB, c.OCB, c.ACR, c.OIRRestricted, c.OIP, c.TIP, c.TIR, c.CW,
		len(c.Unsupported), string(uns), string(eng))
	return err
}

// errCompile marks a document that cannot be compiled; the write that
// carried it still succeeds.
type errCompile struct{ error }

func (e errCompile) Unwrap() error { return e.error }

// CompileStats is the outcome of a compile run.
type CompileStats struct {
	// Documents is the number of stored documents; Compiled how many rows
	// this run wrote; Current how many were already up to date.
	Documents, Compiled, Current int
	// Failed are documents that do not parse (they keep no compiled row);
	// Orphans are compiled rows whose subscriber is gone, removed.
	Failed, Orphans int
	// FailedIMSIs lists up to 20 of the failed ones.
	FailedIMSIs []string
}

// CompileAll brings the compiled view in step with the documents. It is
// idempotent and resumable: only rows that are missing or whose version,
// etag or format differ are written (all of them with force), one
// transaction per subscriber, in IMSI order, so a run that stops can be
// started again. progress, if set, is called after each batch.
func (s *Store) CompileAll(ctx context.Context, force bool, progress func(CompileStats)) (CompileStats, error) {
	var st CompileStats
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM services`).Scan(&st.Documents); err != nil {
		return st, err
	}
	after := ""
	for {
		rows, err := s.db.QueryContext(ctx, `SELECT s.imsi FROM services s LEFT JOIN services_compiled c ON c.imsi = s.imsi
			WHERE s.imsi > ? AND (? OR c.imsi IS NULL OR c.version <> s.version OR c.etag <> s.etag OR c.format <> ?)
			ORDER BY s.imsi LIMIT 200`, after, force, simservs.CompiledFormat)
		if err != nil {
			return st, err
		}
		var batch []string
		for rows.Next() {
			var imsi string
			if err := rows.Scan(&imsi); err != nil {
				_ = rows.Close()
				return st, err
			}
			batch = append(batch, imsi)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return st, err
		}
		_ = rows.Close()
		if len(batch) == 0 {
			break
		}
		for _, imsi := range batch {
			if err := ctx.Err(); err != nil {
				return st, err
			}
			switch err := s.compileOne(ctx, imsi); {
			case err == nil:
				st.Compiled++
			default:
				var ce errCompile
				if !errors.As(err, &ce) {
					return st, err
				}
				st.Failed++
				if len(st.FailedIMSIs) < 20 {
					st.FailedIMSIs = append(st.FailedIMSIs, imsi)
				}
			}
			after = imsi
		}
		if progress != nil {
			progress(st)
		}
	}
	st.Current = st.Documents - st.Compiled - st.Failed
	if st.Current < 0 {
		st.Current = 0
	}
	res, err := s.db.ExecContext(ctx, `DELETE c FROM services_compiled c LEFT JOIN services s ON s.imsi = c.imsi WHERE s.imsi IS NULL`)
	if err != nil {
		return st, err
	}
	n, _ := res.RowsAffected()
	st.Orphans = int(n)
	return st, nil
}

// compileOne compiles one subscriber under a row lock, so a concurrent
// write is either before (and compiled here) or after (and compiles
// itself).
func (s *Store) compileOne(ctx context.Context, imsi string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	var lock string
	if err := tx.QueryRowContext(ctx, `SELECT imsi FROM services WHERE imsi = ? FOR UPDATE`, imsi).Scan(&lock); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	cerr := compileRow(ctx, tx, imsi)
	if cerr != nil {
		var ce errCompile
		if !errors.As(cerr, &ce) {
			return cerr
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return cerr
}

// CompiledCounts says how many documents have a current compiled row, a
// stale one (document changed by code that does not know the view) or none.
type CompiledCounts struct {
	Documents int `json:"documents"`
	Current   int `json:"current"`
	Stale     int `json:"stale"`
	Missing   int `json:"missing"`
}

// CompiledCounts counts them.
func (s *Store) CompiledCounts(ctx context.Context) (CompiledCounts, error) {
	var c CompiledCounts
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(c.imsi IS NOT NULL AND c.version = s.version AND c.etag = s.etag AND c.format = ?), 0),
		COALESCE(SUM(c.imsi IS NOT NULL AND NOT (c.version = s.version AND c.etag = s.etag AND c.format = ?)), 0),
		COALESCE(SUM(c.imsi IS NULL), 0)
		FROM services s LEFT JOIN services_compiled c ON c.imsi = s.imsi`, simservs.CompiledFormat, simservs.CompiledFormat).
		Scan(&c.Documents, &c.Current, &c.Stale, &c.Missing)
	return c, err
}

// FleetFilter selects rows of the fleet view. Only rows whose compiled
// view is current are considered.
type FleetFilter struct {
	// CFUOn: subscribers with unconditional forwarding on.
	CFUOn bool
	// ForwardsTo: subscribers with an active forward (any of the five
	// standard slots) to this number or URI.
	ForwardsTo string
	// Unsupported: subscribers with rules the engine cannot evaluate.
	Unsupported bool
}

// FleetRow is one subscriber of the fleet view.
type FleetRow struct {
	IMSI        string                     `json:"imsi"`
	MSISDN      string                     `json:"msisdn"`
	CFU         simservs.Divert            `json:"cfu"`
	CFB         simservs.Divert            `json:"cfb"`
	CFNRy       simservs.Divert            `json:"cfnry"`
	CFNRc       simservs.Divert            `json:"cfnrc"`
	CFNL        simservs.Divert            `json:"cfnl"`
	DND         bool                       `json:"dnd"`
	Unsupported []simservs.UnsupportedRule `json:"unsupported"`
}

// Fleet lists matching subscribers in IMSI order, after the given IMSI
// (the cursor; "" starts), at most limit (default 50, at most 500). next
// is the cursor for the following page, "" at the end.
func (s *Store) Fleet(ctx context.Context, f FleetFilter, after string, limit int) (rows []FleetRow, next string, err error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	where := []string{"c.imsi > ?", "c.version = s.version", "c.etag = s.etag", "c.format = ?"}
	args := []any{after, simservs.CompiledFormat}
	var want string
	if f.CFUOn {
		where = append(where, "c.cfu_on = 1")
	}
	if f.Unsupported {
		where = append(where, "c.unsupported_count > 0")
	}
	if t := strings.TrimSpace(f.ForwardsTo); t != "" {
		want = normTarget(t)
		// Numbers are written with and without '+' or separators, so the
		// exact match is made in Go on the normalised form.
		where = append(where, "(c.cfu_on OR c.cfb_on OR c.cfnry_on OR c.cfnrc_on OR c.cfnl_on)")
	}
	rs, err := s.db.QueryContext(ctx, `SELECT c.imsi, s.msisdn, c.cfu_on, c.cfu_target, c.cfb_on, c.cfb_target, c.cfnry_on, c.cfnry_target,
		c.cfnrc_on, c.cfnrc_target, c.cfnl_on, c.cfnl_target, s.dnd, c.unsupported_json
		FROM services_compiled c JOIN services s ON s.imsi = c.imsi WHERE `+strings.Join(where, " AND ")+` ORDER BY c.imsi`, args...)
	if err != nil {
		return nil, "", err
	}
	defer rs.Close()
	rows = []FleetRow{}
	for rs.Next() {
		var r FleetRow
		var uns string
		if err := rs.Scan(&r.IMSI, &r.MSISDN, &r.CFU.On, &r.CFU.Target, &r.CFB.On, &r.CFB.Target, &r.CFNRy.On, &r.CFNRy.Target,
			&r.CFNRc.On, &r.CFNRc.Target, &r.CFNL.On, &r.CFNL.Target, &r.DND, &uns); err != nil {
			return nil, "", err
		}
		if want != "" && !forwardsTo(r, want) {
			continue
		}
		if len(rows) == limit {
			return rows, rows[len(rows)-1].IMSI, nil
		}
		if err := json.Unmarshal([]byte(uns), &r.Unsupported); err != nil || r.Unsupported == nil {
			r.Unsupported = []simservs.UnsupportedRule{}
		}
		rows = append(rows, r)
	}
	return rows, "", rs.Err()
}

func forwardsTo(r FleetRow, want string) bool {
	for _, d := range []simservs.Divert{r.CFU, r.CFB, r.CFNRy, r.CFNRc, r.CFNL} {
		if d.On && normTarget(d.Target) == want {
			return true
		}
	}
	return false
}

// normTarget is a forwarding target in comparable form: the digits of a
// number (no '+', no visual separators) or the lower-cased URI.
func normTarget(t string) string {
	if n := simservs.TargetNumber(t); n != "" {
		return strings.TrimPrefix(n, "+")
	}
	return strings.ToLower(strings.TrimSpace(t))
}

// Services is what the engine decides from for this record: the compiled
// engine form while the compiled row is current, else the document parsed.
// Both give the same Services. source is "compiled" or "xml"; reason, for
// xml, is why the compiled form was not used: "missing" (no row), "stale"
// (the document changed since) or "unreadable" (a form this build does not
// read).
func (r Record) Services() (svc simservs.Services, source, reason string, err error) {
	switch {
	case len(r.Engine) > 0:
		if svc, err = simservs.ParseEngine(r.Engine); err == nil {
			return svc, "compiled", "", nil
		}
		reason = "unreadable"
	case r.CompiledVersion == 0:
		reason = "missing"
	default:
		reason = "stale"
	}
	doc, err := simservs.ParseDocument(r.Doc)
	if err != nil {
		return simservs.Services{}, "xml", reason, fmt.Errorf("document of %s: %w", r.IMSI, err)
	}
	return simservs.Read(doc), "xml", reason, nil
}
