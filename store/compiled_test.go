package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Easy5GCore/EasyCore-MMTel/simservs"
	"github.com/Easy5GCore/EasyCore-MMTel/xcap"
	"github.com/pressly/goose/v3"
)

// These tests need a MariaDB server: set MMTEL_TEST_DSN to a DSN without a
// database ("user:password@tcp(127.0.0.1:3306)/"), for an account that may
// create databases named mmtel_t_*. Without it they are skipped. CI runs
// them against a MariaDB service.

var dbSeq atomic.Int32

func testStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("MMTEL_TEST_DSN")
	if dsn == "" {
		t.Skip("MMTEL_TEST_DSN is not set")
	}
	name := fmt.Sprintf("mmtel_t_%d_%d", os.Getpid(), dbSeq.Add(1))
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE DATABASE `" + name + "` DEFAULT CHARSET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE `" + name + "`"); _ = admin.Close() })
	db, err := sql.Open("mysql", dsn+name+"?parseTime=true&loc=UTC&multiStatements=true")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := New(db)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st, db
}

func docWith(t *testing.T, edit func(f *simservs.Form)) []byte {
	t.Helper()
	d := simservs.NewDocument(simservs.DefaultProvision())
	f := simservs.FormOf(d)
	edit(&f)
	out, err := simservs.ApplyForm(d, f)
	if err != nil {
		t.Fatal(err)
	}
	xcap.Indent(out)
	return xcap.MarshalDocument(out)
}

func cfuDoc(t *testing.T, target string) []byte {
	return docWith(t, func(f *simservs.Form) {
		f.CDIVActive = true
		f.CFU = simservs.Forward{Active: true, Target: target}
	})
}

const (
	imsiA = "001010000000001"
	imsiB = "001010000000002"
	imsiC = "001010000000003"
)

func put(t *testing.T, st *Store, imsi, msisdn string, doc []byte, expect int) Record {
	t.Helper()
	r, err := st.Put(context.Background(), Change{IMSI: imsi, MSISDN: msisdn, Doc: doc, Expect: expect, Source: SourceGUI})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMigrationAddsCompiledTable(t *testing.T) {
	st, db := testStore(t)
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'services_compiled'`).Scan(&n); err != nil || n < 25 {
		t.Fatalf("services_compiled has %d columns (%v)", n, err)
	}
	// Running again changes nothing.
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	var v int
	if err := db.QueryRow(`SELECT MAX(version_id) FROM goose_db_version`).Scan(&v); err != nil || v != 3 {
		t.Fatalf("goose version %d (%v)", v, err)
	}
}

func TestPutWritesCompiledInTheSameTransaction(t *testing.T) {
	st, db := testStore(t)
	ctx := context.Background()
	r := put(t, st, imsiA, "15125550100", cfuDoc(t, "tel:+15125550111"), 0)
	if len(r.Engine) == 0 || r.CompiledVersion != 1 {
		t.Fatalf("a new record has no current compiled row: engine %d bytes, version %d", len(r.Engine), r.CompiledVersion)
	}
	var on bool
	var target, msisdn string
	if err := db.QueryRow(`SELECT cfu_on, cfu_target, msisdn FROM services_compiled WHERE imsi = ?`, imsiA).Scan(&on, &target, &msisdn); err != nil || !on || target != "tel:+15125550111" || msisdn != "15125550100" {
		t.Fatalf("%v %v %q %q", err, on, target, msisdn)
	}
	// An update moves the row to the new version.
	r = put(t, st, imsiA, "", cfuDoc(t, "tel:+15125550222"), r.Version)
	if r.CompiledVersion != 2 || len(r.Engine) == 0 {
		t.Fatalf("version %d", r.CompiledVersion)
	}
	svc, src, _, err := r.Services()
	if err != nil || src != "compiled" || svc.CDIV.Rules[0].Target != "tel:+15125550222" {
		t.Fatalf("%v %s %+v", err, src, svc.CDIV)
	}
	// A conflicting write leaves the compiled row as it was.
	if _, err := st.Put(ctx, Change{IMSI: imsiA, Doc: cfuDoc(t, "tel:+15125550333"), Expect: 1, Source: SourceUt}); !errors.Is(err, ErrConflict) {
		t.Fatalf("%v", err)
	}
	var tgt string
	if err := db.QueryRow(`SELECT cfu_target FROM services_compiled WHERE imsi = ?`, imsiA).Scan(&tgt); err != nil || tgt != "tel:+15125550222" {
		t.Fatalf("%v %q", err, tgt)
	}
	// The number follows the HSS.
	if err := st.SetMSISDN(ctx, imsiA, "15125550199"); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT msisdn FROM services_compiled WHERE imsi = ?`, imsiA).Scan(&tgt); err != nil || tgt != "15125550199" {
		t.Fatalf("%v %q", err, tgt)
	}
	// Deleting the subscriber deletes the view.
	if err := st.Delete(ctx, imsiA); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM services_compiled`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d compiled rows after delete", n)
	}
}

func TestDocumentThatDoesNotCompileStillSaves(t *testing.T) {
	st, db := testStore(t)
	r := put(t, st, imsiA, "", []byte("<not-a-simservs-document"), 0)
	if len(r.Engine) != 0 || r.CompiledVersion != 0 {
		t.Fatalf("%+v", r)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM services_compiled`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d", n)
	}
	// Fixing it compiles it.
	r = put(t, st, imsiA, "", cfuDoc(t, "tel:+15125550111"), r.Version)
	if len(r.Engine) == 0 {
		t.Fatal("no compiled row after the fix")
	}
}

// What an older daemon does after a rollback: writes the document without
// knowing the compiled table.
func oldWriter(t *testing.T, db *sql.DB, imsi string, doc []byte) {
	t.Helper()
	if _, err := db.Exec(`UPDATE services SET doc = ?, etag = ?, version = version + 1 WHERE imsi = ?`, string(doc), ETag(doc), imsi); err != nil {
		t.Fatal(err)
	}
}

func TestStaleCompiledRowIsNeverUsed(t *testing.T) {
	st, db := testStore(t)
	ctx := context.Background()
	put(t, st, imsiA, "15125550100", cfuDoc(t, "tel:+15125550111"), 0)
	oldWriter(t, db, imsiA, cfuDoc(t, "tel:+15125550999"))
	r, err := st.Get(ctx, imsiA)
	if err != nil || len(r.Engine) != 0 || r.CompiledVersion != 1 {
		t.Fatalf("%v engine %d version %d", err, len(r.Engine), r.CompiledVersion)
	}
	if _, src, why, err := r.Services(); err != nil || src != "xml" || why != "stale" {
		t.Fatalf("%v %s %s", err, src, why)
	}
	// Delete and re-create by older code: same version number, other
	// document. The etag keeps the orphan row out.
	if _, err := db.Exec(`DELETE FROM services WHERE imsi = ?`, imsiA); err != nil {
		t.Fatal(err)
	}
	other := cfuDoc(t, "tel:+15125550444")
	if _, err := db.Exec(`INSERT INTO services (imsi, msisdn, doc, etag, version, dnd, updated_by) VALUES (?, '15125550100', ?, ?, 1, 0, 'x')`, imsiA, string(other), ETag(other)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE services_compiled SET version = 1 WHERE imsi = ?`, imsiA); err != nil {
		t.Fatal(err)
	}
	r, _ = st.Get(ctx, imsiA)
	if len(r.Engine) != 0 {
		t.Fatal("an orphan compiled row of another document was used")
	}
	// The next compile run repairs it.
	cs, err := st.CompileAll(ctx, false, nil)
	if err != nil || cs.Compiled != 1 {
		t.Fatalf("%v %+v", err, cs)
	}
	r, _ = st.Get(ctx, imsiA)
	if _, src, _, _ := r.Services(); src != "compiled" {
		t.Fatalf("source %s", src)
	}
}

func TestCompileAllIsIdempotentAndResumable(t *testing.T) {
	st, db := testStore(t)
	ctx := context.Background()
	// Documents written without the view, as before the upgrade.
	for i := 0; i < 250; i++ {
		doc := cfuDoc(t, fmt.Sprintf("tel:+1512555%04d", i))
		if i%100 == 7 {
			doc = []byte("<broken")
		}
		if _, err := db.Exec(`INSERT INTO services (imsi, msisdn, doc, etag, version, dnd, updated_by) VALUES (?, ?, ?, ?, 1, 0, 'x')`,
			fmt.Sprintf("00101%010d", i), fmt.Sprintf("1512555%04d", i), string(doc), ETag(doc)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO services_compiled (imsi, version, etag, format, unsupported_json, engine_json) VALUES ('009990000000001', 1, 'x', 1, '[]', '{}')`); err != nil {
		t.Fatal(err)
	}
	// Stop after the first batch.
	cctx, cancel := context.WithCancel(ctx)
	_, err := st.CompileAll(cctx, false, func(CompileStats) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	var done int
	_ = db.QueryRow(`SELECT COUNT(*) FROM services_compiled WHERE imsi LIKE '00101%'`).Scan(&done)
	if done == 0 || done >= 250 {
		t.Fatalf("%d compiled after an interrupted run", done)
	}
	// The next run finishes only what is left.
	cs, err := st.CompileAll(ctx, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cs.Documents != 250 || cs.Failed != 3 || cs.Compiled != 247-done || cs.Orphans != 1 || len(cs.FailedIMSIs) != 3 {
		t.Fatalf("%+v (first run compiled %d)", cs, done)
	}
	// And a third run does nothing.
	cs, err = st.CompileAll(ctx, false, nil)
	if err != nil || cs.Compiled != 0 || cs.Failed != 3 {
		t.Fatalf("%v %+v", err, cs)
	}
	counts, _ := st.CompiledCounts(ctx)
	if counts.Documents != 250 || counts.Current != 247 || counts.Missing != 3 || counts.Stale != 0 {
		t.Fatalf("%+v", counts)
	}
	// Force rewrites every row.
	cs, err = st.CompileAll(ctx, true, nil)
	if err != nil || cs.Compiled != 247 {
		t.Fatalf("%v %+v", err, cs)
	}
}

func TestFleetReads(t *testing.T) {
	st, _ := testStore(t)
	ctx := context.Background()
	put(t, st, imsiA, "15125550101", cfuDoc(t, "tel:+15125550999"), 0)
	put(t, st, imsiB, "15125550102", docWith(t, func(f *simservs.Form) {
		f.CDIVActive = true
		f.CFB = simservs.Forward{Active: true, Target: "sip:+1-512-555-0999@ims.example.net"}
		f.CFU = simservs.Forward{Active: false, Target: "tel:+15125550999"}
	}), 0)
	unsupported := `<simservs xmlns="` + simservs.NS + `" xmlns:cp="` + simservs.NSCP + `"><communication-diversion active="true"><cp:ruleset>` +
		`<cp:rule id="r"><cp:conditions><cp:sphere value="work"/></cp:conditions><cp:actions><forward-to><target>tel:+15125550888</target></forward-to></cp:actions></cp:rule>` +
		`<cp:rule id="u"><cp:conditions/><cp:actions><forward-to><target>tel:+15125550888</target></forward-to></cp:actions></cp:rule>` +
		`</cp:ruleset></communication-diversion></simservs>`
	put(t, st, imsiC, "15125550103", []byte(unsupported), 0)

	rows, next, err := st.Fleet(ctx, FleetFilter{CFUOn: true}, "", 10)
	if err != nil || next != "" || len(rows) != 2 || rows[0].IMSI != imsiA || rows[1].IMSI != imsiC {
		t.Fatalf("cfu: %v %q %+v", err, next, rows)
	}
	// B has a deactivated CFU and a CFB to the same number as A's CFU.
	rows, _, err = st.Fleet(ctx, FleetFilter{ForwardsTo: "+1 512 555 0999"}, "", 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("spaces are not a normal form: %v %+v", err, rows)
	}
	rows, _, err = st.Fleet(ctx, FleetFilter{ForwardsTo: "tel:+15125550999"}, "", 10)
	if err != nil || len(rows) != 2 || rows[0].IMSI != imsiA || rows[1].IMSI != imsiB {
		t.Fatalf("forwards to: %v %+v", err, rows)
	}
	rows, _, _ = st.Fleet(ctx, FleetFilter{ForwardsTo: "15125550888"}, "", 10)
	if len(rows) != 1 || rows[0].IMSI != imsiC || len(rows[0].Unsupported) != 1 {
		t.Fatalf("%+v", rows)
	}
	rows, _, err = st.Fleet(ctx, FleetFilter{Unsupported: true}, "", 10)
	if err != nil || len(rows) != 1 || rows[0].IMSI != imsiC || rows[0].Unsupported[0].Conditions[0] != "cp:sphere" {
		t.Fatalf("unsupported: %v %+v", err, rows)
	}
	// Paging.
	rows, next, _ = st.Fleet(ctx, FleetFilter{}, "", 2)
	if len(rows) != 2 || next != imsiB {
		t.Fatalf("%v %q", rows, next)
	}
	rows, next, _ = st.Fleet(ctx, FleetFilter{}, next, 2)
	if len(rows) != 1 || rows[0].IMSI != imsiC || next != "" {
		t.Fatalf("%v %q", rows, next)
	}
}

// Rollback: a database migrated by this code must still open with code
// that has only the first two migrations (every release before this one).
func TestOlderMigrationSetAcceptsNewerDatabase(t *testing.T) {
	st, db := testStore(t)
	ctx := context.Background()
	put(t, st, imsiA, "15125550100", cfuDoc(t, "tel:+15125550111"), 0)

	old := fstest.MapFS{}
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "00003_") {
			continue
		}
		b, _ := fs.ReadFile(migrationsFS, "migrations/"+e.Name())
		old[e.Name()] = &fstest.MapFile{Data: b}
	}
	if len(old) != 2 {
		t.Fatalf("%d old migrations", len(old))
	}
	// The same call the released daemon makes at start.
	p, err := goose.NewProvider(goose.DialectMySQL, db, old)
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Up(ctx)
	if err != nil {
		t.Fatalf("an older migration set fails on the newer database: %v", err)
	}
	if len(res) != 0 {
		t.Fatalf("an older migration set did something: %+v", res)
	}
	// And the old statements work: a write by old code, then new code
	// reads it with the XML.
	oldWriter(t, db, imsiA, cfuDoc(t, "tel:+15125550777"))
	r, err := st.Get(ctx, imsiA)
	if err != nil {
		t.Fatal(err)
	}
	svc, src, why, err := r.Services()
	if err != nil || src != "xml" || why != "stale" || svc.CDIV.Rules[0].Target != "tel:+15125550777" {
		t.Fatalf("%v %s %s", err, src, why)
	}
	// The new code can also take the table away (its Down) and the old
	// code still runs.
	if _, err := db.Exec(`DROP TABLE services_compiled`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM goose_db_version WHERE version_id = 3`); err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(ctx, imsiA); err != nil {
		t.Fatal(err)
	}
	_ = time.Now
}
