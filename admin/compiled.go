package admin

import (
	"context"
	"errors"

	"github.com/Easy5GCore/EasyCore-MMTel/engine"
	"github.com/Easy5GCore/EasyCore-MMTel/store"
)

// CompiledStore is what the fleet reads and the compiled view need from the
// database (store.Store has it; a store without it makes these calls
// fail with ErrNoFleet).
type CompiledStore interface {
	Fleet(ctx context.Context, f store.FleetFilter, after string, limit int) ([]store.FleetRow, string, error)
	CompileAll(ctx context.Context, force bool, progress func(store.CompileStats)) (store.CompileStats, error)
	CompiledCounts(ctx context.Context) (store.CompiledCounts, error)
}

// ErrNoFleet means the store has no compiled view.
var ErrNoFleet = errors.New("this store has no compiled services view")

func (s *Service) compiled(ctx context.Context) (CompiledStore, error) {
	st, err := s.open(ctx)
	if err != nil {
		return nil, err
	}
	cs, ok := st.(CompiledStore)
	if !ok {
		return nil, ErrNoFleet
	}
	return cs, nil
}

// FleetPage is one page of a fleet read. Next is the cursor for the
// following page ("" at the end); pass it back as after.
type FleetPage struct {
	Rows []store.FleetRow `json:"rows"`
	Next string           `json:"next,omitempty" required:"false"`
}

func (s *Service) fleet(ctx context.Context, f store.FleetFilter, after string, limit int) (FleetPage, error) {
	cs, err := s.compiled(ctx)
	if err != nil {
		return FleetPage{}, err
	}
	rows, next, err := cs.Fleet(ctx, f, after, limit)
	return FleetPage{Rows: rows, Next: next}, err
}

// WithCFU lists the subscribers who have unconditional call forwarding on,
// in IMSI order, a page at a time (limit 1 to 500, default 50).
func (s *Service) WithCFU(ctx context.Context, after string, limit int) (FleetPage, error) {
	return s.fleet(ctx, store.FleetFilter{CFUOn: true}, after, limit)
}

// ForwardingTo lists the subscribers with an active forward (of any kind)
// to a number or URI, written in any usual form (+1512..., tel:, sip:).
func (s *Service) ForwardingTo(ctx context.Context, target, after string, limit int) (FleetPage, error) {
	if target == "" {
		return FleetPage{}, errors.Join(ErrInvalid, errors.New("a target is required"))
	}
	return s.fleet(ctx, store.FleetFilter{ForwardsTo: target}, after, limit)
}

// WithUnsupported lists the subscribers who have rules with conditions the
// TAS cannot evaluate (each row names them).
func (s *Service) WithUnsupported(ctx context.Context, after string, limit int) (FleetPage, error) {
	return s.fleet(ctx, store.FleetFilter{Unsupported: true}, after, limit)
}

// CompiledCounts says how many documents have a current compiled view.
func (s *Service) CompiledCounts(ctx context.Context) (store.CompiledCounts, error) {
	cs, err := s.compiled(ctx)
	if err != nil {
		return store.CompiledCounts{}, err
	}
	return cs.CompiledCounts(ctx)
}

// RebuildCompiled rebuilds the compiled view from the documents: only the
// rows that are missing or stale, or every row with force. The daemon does
// the first at every start; this is for after a restore or a doubt.
func (s *Service) RebuildCompiled(ctx context.Context, force bool) (store.CompileStats, error) {
	cs, err := s.compiled(ctx)
	if err != nil {
		return store.CompileStats{}, err
	}
	return cs.CompileAll(ctx, force, nil)
}

// mailboxFinder is the voicemail side of a store.
type mailboxFinder interface {
	FindMailbox(ctx context.Context, identity string) (store.Mailbox, error)
	Mailbox(ctx context.Context, imsi string) (store.Mailbox, error)
}

// Simulate is the dry-run decision: what the TAS decides for a call, and
// which rules matched, from the stored services. cfg is the engine
// configuration of the site (the daemon's Config.EngineConfig). It runs
// engine.Decide, the function production calls, and changes nothing.
func (s *Service) Simulate(ctx context.Context, cfg engine.Config, sc engine.Scenario) (engine.Simulation, error) {
	ost, err := s.open(ctx)
	if err != nil {
		return engine.Simulation{}, err
	}
	st, ok := ost.(interface {
		Find(ctx context.Context, identity string) (store.Record, error)
	})
	if !ok {
		return engine.Simulation{}, ErrNoFleet
	}
	mb, _ := ost.(mailboxFinder)
	box := func(imsi string) engine.Mailbox {
		if mb == nil || !cfg.Voicemail.Enabled {
			return engine.Mailbox{}
		}
		m, err := mb.Mailbox(ctx, imsi)
		if err != nil {
			return engine.Mailbox{}
		}
		return engine.Mailbox{Box: m.MSISDN, Enabled: m.Enabled, Busy: m.OnBusy, NoAnswer: m.OnNoAnswer, Unreach: m.OnUnreachable}
	}
	lookup := func(id string) (engine.Subscriber, bool, error) {
		rec, err := st.Find(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			if mb != nil && cfg.Voicemail.Enabled {
				if m, err := mb.FindMailbox(ctx, id); err == nil {
					return engine.Subscriber{IMSI: m.IMSI, MSISDN: m.MSISDN, Mailbox: box(m.IMSI)}, true, nil
				}
			}
			return engine.Subscriber{}, false, nil
		}
		if err != nil {
			return engine.Subscriber{}, false, err
		}
		svc, _, _, err := rec.Services()
		if err != nil {
			return engine.Subscriber{}, false, err
		}
		return engine.Subscriber{IMSI: rec.IMSI, MSISDN: rec.MSISDN, Doc: svc, DND: rec.DND, Mailbox: box(rec.IMSI)}, true, nil
	}
	return engine.Simulate(cfg, sc, lookup)
}
