package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/Easy5GCore/EasyCore-MMTel/engine"
	"github.com/Easy5GCore/EasyCore-MMTel/simservs"
	"github.com/Easy5GCore/EasyCore-MMTel/store"
)

func TestFleetNeedsACompiledStore(t *testing.T) {
	s := NewWith(newMem())
	if _, err := s.WithCFU(context.Background(), "", 10); !errors.Is(err, ErrNoFleet) {
		t.Fatalf("%v", err)
	}
	if _, err := s.Simulate(context.Background(), engine.Config{}, engine.Scenario{Called: "+1"}); !errors.Is(err, ErrNoFleet) {
		t.Fatalf("%v", err)
	}
}

// Against a real database (MMTEL_TEST_DSN, see the store tests): the fleet
// reads, the rebuild and the dry run through the admin service.
func TestFleetAndSimulateOnADatabase(t *testing.T) {
	dsn := os.Getenv("MMTEL_TEST_DSN")
	if dsn == "" {
		t.Skip("MMTEL_TEST_DSN is not set")
	}
	name := fmt.Sprintf("mmtel_t_admin_%d", os.Getpid())
	adm, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer adm.Close()
	if _, err := adm.Exec("CREATE DATABASE `" + name + "` DEFAULT CHARSET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	defer adm.Exec("DROP DATABASE `" + name + "`") //nolint:errcheck
	db, err := sql.Open("mysql", dsn+name+"?parseTime=true&loc=UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st := store.New(db)
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	svc := NewWith(st)
	set := Settings{Domain: "ims.example.net", Provision: simservs.DefaultProvision()}

	// Subscribers through the service itself (the GUI path).
	for i, target := range []string{"tel:+15125550999", "tel:+15125550998"} {
		imsi, msisdn := fmt.Sprintf("00101000000000%d", i+1), fmt.Sprintf("1512555010%d", i)
		cur, err := svc.Get(ctx, imsi, msisdn, set)
		if err != nil {
			t.Fatal(err)
		}
		f := cur.Form
		f.CDIVActive = true
		f.CFU = simservs.Forward{Active: true, Target: target}
		if _, err := svc.PutForm(ctx, imsi, msisdn, f, cur.Version, "tester", set); err != nil {
			t.Fatal(err)
		}
	}
	page, err := svc.WithCFU(ctx, "", 1)
	if err != nil || len(page.Rows) != 1 || page.Next == "" {
		t.Fatalf("%v %+v", err, page)
	}
	page, err = svc.WithCFU(ctx, page.Next, 10)
	if err != nil || len(page.Rows) != 1 || page.Rows[0].CFU.Target != "tel:+15125550998" {
		t.Fatalf("%v %+v", err, page)
	}
	page, err = svc.ForwardingTo(ctx, "+15125550999", "", 10)
	if err != nil || len(page.Rows) != 1 || page.Rows[0].IMSI != "001010000000001" {
		t.Fatalf("%v %+v", err, page)
	}
	if page, _ := svc.WithUnsupported(ctx, "", 10); len(page.Rows) != 0 {
		t.Fatalf("%+v", page)
	}
	counts, err := svc.CompiledCounts(ctx)
	if err != nil || counts.Documents != 2 || counts.Current != 2 {
		t.Fatalf("%v %+v", err, counts)
	}
	// Rebuild after the compiled rows are lost.
	if _, err := db.Exec(`DELETE FROM services_compiled`); err != nil {
		t.Fatal(err)
	}
	if c, _ := svc.CompiledCounts(ctx); c.Missing != 2 {
		t.Fatalf("%+v", c)
	}
	cs, err := svc.RebuildCompiled(ctx, false)
	if err != nil || cs.Compiled != 2 {
		t.Fatalf("%v %+v", err, cs)
	}
	// The dry run reads the stored services.
	cfg := engine.Config{Domain: "ims.example.net", CountryCode: "1", IntlPrefix: "011", MaxDiversions: 5}
	sim, err := svc.Simulate(ctx, cfg, engine.Scenario{Caller: "+15125550200", Called: "+15125550100"})
	if err != nil || sim.Outcome.Action != "divert" || sim.Outcome.Service != "CFU" || len(sim.Matched) != 1 {
		t.Fatalf("%v %+v", err, sim)
	}
}
