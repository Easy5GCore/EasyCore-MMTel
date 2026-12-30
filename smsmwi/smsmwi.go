// Package smsmwi sends the voicemail indication by SMS: a message-waiting
// indication (3GPP TS 23.040 §9.2.3.24.2, the special SMS message
// indication) submitted to the SMSC over SMPP 3.4 as a transmitter.
//
// The SMSC is the one the IMS node runs (VectorCore SMSC). When it does not
// know the SMPP account or its password, Sender sets the account through
// the SMSC's REST API on 127.0.0.1 and binds again.
package smsmwi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MWI is one indication: the mailbox's count of new messages for To.
type MWI struct {
	From  string // the voicemail number (digits; "+" for international)
	To    string // the subscriber
	Count int
}

// UDH is the user data header: IEI 0x01, length 2, octet 1 0x00 (voice
// message waiting, profile 1, discard the message after updating the
// indication), octet 2 the count (0–255).
func UDH(count int) []byte {
	return []byte{0x04, 0x01, 0x02, 0x00, byte(min(max(count, 0), 255))}
}

// DCS is the data coding scheme: the message waiting indication group
// (discard message), voicemail, indication on while count > 0.
func DCS(count int) byte {
	if count > 0 {
		return 0xC8
	}
	return 0xC0
}

// Sender sends indications to an SMSC.
type Sender struct {
	// SMPP is the SMSC's SMPP server (host:port).
	SMPP string
	// API is the SMSC's REST API base, such as http://127.0.0.1:8092.
	API string
	// Name, SystemID and Password are the SMPP account.
	Name, SystemID, Password string
	// HTTP is the client for the REST API; nil means a 5 s timeout.
	HTTP *http.Client
}

// New returns a sender for the SMSC whose REST API listens on
// 127.0.0.1:apiPort.
func New(smppAddr string, apiPort int, name, systemID, password string) *Sender {
	return &Sender{SMPP: smppAddr, API: fmt.Sprintf("http://127.0.0.1:%d", apiPort), Name: name,
		SystemID: systemID, Password: password, HTTP: &http.Client{Timeout: 5 * time.Second}}
}

// Send sends m and returns the SMSC's message id. When the SMSC refuses
// the bind (it does not know the account or its password), the account is
// set first and the bind retried while the SMSC reloads its accounts.
func (s *Sender) Send(ctx context.Context, m MWI) (string, error) {
	id, err := Submit(ctx, s.SMPP, s.SystemID, s.Password, m)
	if !bindRefused(err) {
		return id, err
	}
	if err := s.ensureAccount(ctx); err != nil {
		return "", err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		id, err = Submit(ctx, s.SMPP, s.SystemID, s.Password, m)
		if !bindRefused(err) || time.Now().After(deadline) {
			return id, err
		}
	}
}

// Submit binds to the SMPP server at addr and submits the indication:
// esm_class with UDHI, the coding group as data_coding and a short_message
// that is only the header (no text). It returns the SMSC's message id.
func Submit(ctx context.Context, addr, systemID, password string, m MWI) (string, error) {
	sTon, sNpi, src, err := address(m.From)
	if err != nil {
		return "", fmt.Errorf("sender: %w", err)
	}
	dTon, dNpi, dst, err := address(m.To)
	if err != nil {
		return "", fmt.Errorf("recipient: %w", err)
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", fmt.Errorf("the SMSC's SMPP server is not answering: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	c := &smppConn{rw: bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))}
	var b bytes.Buffer
	w := cstr{&b}
	w.s(systemID)
	w.s(password)
	w.s("EASYIMS")
	w.u8(0x34)
	w.u8(0)
	w.u8(0)
	w.s("")
	if _, err := c.call("bind_transmitter", cmdBindTransmitter, cmdBindTransmitterR, b.Bytes()); err != nil {
		return "", err
	}
	b.Reset()
	sm := UDH(m.Count)
	w.s("") // service_type
	w.u8(sTon)
	w.u8(sNpi)
	w.s(src)
	w.u8(dTon)
	w.u8(dNpi)
	w.s(dst)
	w.u8(0x40) // esm_class: UDHI
	w.u8(0)    // protocol_id
	w.u8(0)    // priority_flag
	w.s("")    // schedule_delivery_time
	w.s("")    // validity_period
	w.u8(0)    // registered_delivery
	w.u8(1)    // replace_if_present_flag: a newer indication replaces a waiting one
	w.u8(DCS(m.Count))
	w.u8(0) // sm_default_msg_id
	w.u8(byte(len(sm)))
	b.Write(sm)
	resp, err := c.call("submit_sm", cmdSubmitSM, cmdSubmitSMResp, b.Bytes())
	if err != nil {
		return "", err
	}
	id, _, _ := bytes.Cut(resp.body, []byte{0})
	_, _ = c.call("unbind", cmdUnbind, cmdUnbindResp, nil)
	return string(id), nil
}

// account is the SMSC's SMPP server account.
type account struct {
	ID              string `json:"id,omitempty"`
	Name            string `json:"name"`
	SystemID        string `json:"system_id"`
	Password        string `json:"password,omitempty"`
	AllowedIP       string `json:"allowed_ip"`
	BindType        string `json:"bind_type"`
	ThroughputLimit int    `json:"throughput_limit"`
	Enabled         bool   `json:"enabled"`
}

// ensureAccount creates or updates the SMPP server account (a transmitter
// allowed from 127.0.0.1) with this password.
func (s *Sender) ensureAccount(ctx context.Context) error {
	if s.SystemID == "" || s.Password == "" {
		return errors.New("an SMPP account needs a system id and a password")
	}
	var accs []account
	if err := s.do(ctx, http.MethodGet, "/api/v1/smpp/server/accounts", nil, &accs); err != nil {
		return err
	}
	want := account{Name: s.Name, SystemID: s.SystemID, Password: s.Password, AllowedIP: "127.0.0.1",
		BindType: "transmitter", ThroughputLimit: 20, Enabled: true}
	for _, a := range accs {
		if a.SystemID == s.SystemID {
			return s.do(ctx, http.MethodPut, "/api/v1/smpp/server/accounts/"+url.PathEscape(a.ID), want, nil)
		}
	}
	return s.do(ctx, http.MethodPost, "/api/v1/smpp/server/accounts", want, nil)
}

func (s *Sender) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.API+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := s.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("the SMSC is not answering: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Detail == "" {
			e.Detail = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("SMSC %s %s: %d %s", method, path, resp.StatusCode, e.Detail)
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}

// address gives an SMPP address's TON, NPI and digits: "+" and digits is
// international, other digits are left for the SMSC's numbering plan.
func address(v string) (ton, npi byte, addr string, err error) {
	v = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(strings.TrimSpace(v))
	intl := strings.HasPrefix(v, "+")
	v = strings.TrimPrefix(v, "+")
	if v == "" || len(v) > 20 {
		return 0, 0, "", fmt.Errorf("a number needs 1 to 20 digits")
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, 0, "", fmt.Errorf("%q is not a number", v)
		}
	}
	if intl {
		return 1, 1, v, nil
	}
	return 0, 1, v, nil
}

const (
	cmdGenericNack      = 0x80000000
	cmdBindTransmitter  = 0x00000002
	cmdBindTransmitterR = 0x80000002
	cmdSubmitSM         = 0x00000004
	cmdSubmitSMResp     = 0x80000004
	cmdUnbind           = 0x00000006
	cmdUnbindResp       = 0x80000006
	cmdEnquireLink      = 0x00000015
	cmdEnquireLinkResp  = 0x80000015
)

// statusNames are the SMPP 3.4 command_status values (5.1.3) an SMSC
// returns most often.
var statusNames = map[uint32]string{
	0x01: "message length is invalid", 0x02: "command length is invalid", 0x03: "invalid command ID",
	0x04: "incorrect bind status", 0x05: "already bound", 0x08: "system error", 0x0A: "invalid source address",
	0x0B: "invalid destination address", 0x0D: "bind failed", 0x0E: "invalid password", 0x0F: "invalid system ID",
	0x14: "message queue full", 0x45: "submit failed", 0x58: "throttled",
}

// SMPPError is a non-zero command_status.
type SMPPError struct {
	Command string
	Status  uint32
}

func (e *SMPPError) Error() string {
	n := statusNames[e.Status]
	if n == "" {
		n = "error"
	}
	return fmt.Sprintf("%s: SMPP status %#x (%s)", e.Command, e.Status, n)
}

func bindRefused(err error) bool {
	var se *SMPPError
	if !errors.As(err, &se) || se.Command != "bind_transmitter" {
		return false
	}
	return se.Status == 0x0D || se.Status == 0x0E || se.Status == 0x0F
}

type pdu struct {
	cmd, status, seq uint32
	body             []byte
}

type cstr struct{ b *bytes.Buffer }

func (c cstr) s(v string) { c.b.WriteString(v); c.b.WriteByte(0) }
func (c cstr) u8(v byte)  { c.b.WriteByte(v) }

type smppConn struct {
	rw  *bufio.ReadWriter
	seq uint32
}

func (c *smppConn) write(p pdu) error {
	hdr := make([]byte, 16)
	binary.BigEndian.PutUint32(hdr[0:], uint32(16+len(p.body)))
	binary.BigEndian.PutUint32(hdr[4:], p.cmd)
	binary.BigEndian.PutUint32(hdr[8:], p.status)
	binary.BigEndian.PutUint32(hdr[12:], p.seq)
	if _, err := c.rw.Write(append(hdr, p.body...)); err != nil {
		return err
	}
	return c.rw.Flush()
}

func (c *smppConn) read() (pdu, error) {
	hdr := make([]byte, 16)
	if _, err := io.ReadFull(c.rw, hdr); err != nil {
		return pdu{}, err
	}
	n := binary.BigEndian.Uint32(hdr[0:])
	if n < 16 || n > 64*1024 {
		return pdu{}, fmt.Errorf("SMPP PDU length %d is invalid", n)
	}
	p := pdu{cmd: binary.BigEndian.Uint32(hdr[4:]), status: binary.BigEndian.Uint32(hdr[8:]), seq: binary.BigEndian.Uint32(hdr[12:])}
	p.body = make([]byte, n-16)
	if _, err := io.ReadFull(c.rw, p.body); err != nil {
		return pdu{}, err
	}
	return p, nil
}

// call sends a request and waits for its response, answering the SMSC's
// enquire_link meanwhile.
func (c *smppConn) call(name string, cmd, respCmd uint32, body []byte) (pdu, error) {
	c.seq++
	seq := c.seq
	if err := c.write(pdu{cmd: cmd, seq: seq, body: body}); err != nil {
		return pdu{}, fmt.Errorf("%s: %w", name, err)
	}
	for {
		p, err := c.read()
		if err != nil {
			return pdu{}, fmt.Errorf("%s: %w", name, err)
		}
		switch {
		case p.cmd == cmdEnquireLink:
			if err := c.write(pdu{cmd: cmdEnquireLinkResp, seq: p.seq}); err != nil {
				return pdu{}, err
			}
			continue
		case p.seq != seq:
			continue
		case p.cmd == cmdGenericNack || (p.cmd == respCmd && p.status != 0):
			return p, &SMPPError{Command: name, Status: p.status}
		case p.cmd == respCmd:
			return p, nil
		}
		return p, fmt.Errorf("%s: unexpected SMPP command %#x", name, p.cmd)
	}
}
