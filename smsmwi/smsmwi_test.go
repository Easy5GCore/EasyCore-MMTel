package smsmwi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// fakeSMSC is an SMPP server that checks the bind and records submit_sm.
type fakeSMSC struct {
	ln       net.Listener
	mu       sync.Mutex
	submits  [][]byte
	password string // the password the SMSC accepts
}

func newFakeSMSC(t *testing.T, password string) *fakeSMSC {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMSC{ln: ln, password: password}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f
}

func (f *fakeSMSC) accept(pw string) {
	f.mu.Lock()
	f.password = pw
	f.mu.Unlock()
}

func (f *fakeSMSC) serve(conn net.Conn) {
	defer conn.Close()
	for {
		hdr := make([]byte, 16)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(hdr)-16)
		_, _ = io.ReadFull(conn, body)
		cmd, seq := binary.BigEndian.Uint32(hdr[4:]), binary.BigEndian.Uint32(hdr[12:])
		resp := func(c, st uint32, b []byte) {
			h := make([]byte, 16)
			binary.BigEndian.PutUint32(h, uint32(16+len(b)))
			binary.BigEndian.PutUint32(h[4:], c)
			binary.BigEndian.PutUint32(h[8:], st)
			binary.BigEndian.PutUint32(h[12:], seq)
			_, _ = conn.Write(append(h, b...))
		}
		switch cmd {
		case cmdBindTransmitter:
			parts := bytes.Split(body, []byte{0})
			f.mu.Lock()
			ok := string(parts[0]) == "easyims" && string(parts[1]) == f.password
			f.mu.Unlock()
			// An enquire_link before the answer must be handled.
			h := make([]byte, 16)
			binary.BigEndian.PutUint32(h, 16)
			binary.BigEndian.PutUint32(h[4:], cmdEnquireLink)
			binary.BigEndian.PutUint32(h[12:], 999)
			_, _ = conn.Write(h)
			if !ok {
				resp(cmdBindTransmitterR, 0x0E, nil)
				return
			}
			resp(cmdBindTransmitterR, 0, []byte("smsc\x00"))
		case cmdEnquireLinkResp:
		case cmdSubmitSM:
			f.mu.Lock()
			f.submits = append(f.submits, body)
			n := len(f.submits)
			f.mu.Unlock()
			resp(cmdSubmitSMResp, 0, []byte("id"+string(rune('0'+n))+"\x00"))
		case cmdUnbind:
			resp(cmdUnbindResp, 0, nil)
			return
		}
	}
}

func TestSubmit(t *testing.T) {
	for _, tc := range []struct {
		count int
		dcs   byte
		udh   []byte
	}{
		{3, 0xC8, []byte{4, 1, 2, 0, 3}},
		{0, 0xC0, []byte{4, 1, 2, 0, 0}},
		{400, 0xC8, []byte{4, 1, 2, 0, 255}},
	} {
		f := newFakeSMSC(t, "pw")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		id, err := Submit(ctx, f.ln.Addr().String(), "easyims", "pw", MWI{From: "1234", To: "15125550100", Count: tc.count})
		cancel()
		if err != nil || id != "id1" {
			t.Fatalf("%d: %v %q", tc.count, err, id)
		}
		b := f.submits[0]
		want := append([]byte{0, 0, 1}, append([]byte("1234\x00"), append([]byte{0, 1}, []byte("15125550100\x00")...)...)...)
		if !bytes.HasPrefix(b, want) {
			t.Fatalf("addresses %q", b)
		}
		rest := b[len(want):]
		// esm_class, protocol_id, priority, two empty times, registered
		// delivery, replace flag, data_coding, default msg id, length, UDH.
		tail := append([]byte{0x40, 0, 0, 0, 0, 0, 1, tc.dcs, 0, byte(len(tc.udh))}, tc.udh...)
		if !bytes.Equal(rest, tail) {
			t.Fatalf("%d: tail %x, want %x", tc.count, rest, tail)
		}
	}
}

func TestSubmitBadNumbers(t *testing.T) {
	if _, err := Submit(context.Background(), "127.0.0.1:1", "e", "p", MWI{From: "abc", To: "1"}); err == nil {
		t.Fatal("bad sender accepted")
	}
	if _, err := Submit(context.Background(), "127.0.0.1:1", "e", "p", MWI{From: "1", To: ""}); err == nil {
		t.Fatal("empty recipient accepted")
	}
}

// A refused bind sets the account through the SMSC's API, then binds again.
func TestSendSetsTheAccountWhenTheBindIsRefused(t *testing.T) {
	f := newFakeSMSC(t, "old")
	var got []account
	var methods []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method+" "+r.URL.Path)
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode([]account{{ID: "a1", SystemID: "easyims"}})
		case http.MethodPut:
			var a account
			_ = json.NewDecoder(r.Body).Decode(&a)
			got = append(got, a)
			f.accept(a.Password)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer api.Close()
	s := &Sender{SMPP: f.ln.Addr().String(), API: api.URL, Name: "voicemail", SystemID: "easyims", Password: "pw"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := s.Send(ctx, MWI{From: "1234", To: "+15125550100", Count: 1})
	if err != nil || id != "id1" {
		t.Fatalf("send: %v %q", err, id)
	}
	if len(methods) != 2 || methods[1] != "PUT /api/v1/smpp/server/accounts/a1" {
		t.Fatalf("API calls %v", methods)
	}
	if a := got[0]; a.Password != "pw" || a.AllowedIP != "127.0.0.1" || a.BindType != "transmitter" || !a.Enabled || a.Name != "voicemail" {
		t.Fatalf("account %+v", a)
	}
}

func TestSendNeedsAnAccount(t *testing.T) {
	f := newFakeSMSC(t, "old")
	s := &Sender{SMPP: f.ln.Addr().String(), API: "http://127.0.0.1:1", SystemID: "easyims"}
	if _, err := s.Send(context.Background(), MWI{From: "1", To: "2", Count: 1}); err == nil {
		t.Fatal("no password, yet sent")
	}
}
