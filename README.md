# EasyCore-MMTel

The MMTel supplementary services server of [EasyIMS](https://github.com/Easy5GCore/EasyIMS): the Ut interface (XCAP) that phones use to read and change their call settings, and the per-call decisions the IMS telephony application server (Kamailio, `kamailio-tas`) asks for. It also runs voicemail's notification side and the conference focus.

It is a Go module and one daemon, `easyims-mmtel`. EasyIMS nodes build the daemon from a pinned tag of this repository; EasyIMS itself imports the packages it shares with the daemon (the services document model, the store, the admin view).

## What it does

**Ut (XCAP, 3GPP TS 24.623, RFC 4825)**

- Serves the `simservs.ngn.etsi.org` application usage: one services document per subscriber, `users/<identity>/simservs.xml`.
- Implements the full XCAP resource model: a whole document, an element, or an attribute; GET, HEAD, PUT, DELETE and OPTIONS; ETags with `If-Match` / `If-None-Match`; XCAP error bodies (`application/xcap-error+xml`).
- Also serves `xcap-caps/global/index`.
- Responses carry `Cache-Control: no-store`: a phone always reads the network's copy, because a rule changed from the GUI or by a dialled code is in no phone's cache.
- Services:
  - communication diversion (CDIV);
  - originating and terminating identity presentation and restriction (OIP, OIR, TIP, TIR);
  - communication waiting (CW);
  - incoming and outgoing communication barring (ICB, OCB).
- Rule conditions (RFC 4745 common policy, the ETSI simservs conditions):
  - `cp:identity`, including `many` with its `except` lists;
  - `cp:validity` time ranges;
  - busy, no-answer, not-reachable, not-registered;
  - anonymous, communication-diverted, rule-deactivated;
  - media;
  - roaming;
  - international, and international except to the home country.
- Conditions the server cannot evaluate (`cp:sphere`, presence status, external lists, `other-identity`) are refused with 409 when a document is written, unless the site chooses to store them. A stored rule with one never matches as a forwarding rule. As a barring rule it matches only when the site treats unknown barring conditions as a match.
- Hard limits against hostile documents:
  - 1 MiB per document;
  - element depth 64;
  - 50 000 nodes;
  - bounded selectors.
- Authentication, in the configured order:
  - `ims`: the request comes from a registered contact address of the identity in the URI;
  - `digest`: HTTP Digest with the subscriber's Ut password;
  - `subnet`: any request from a trusted network (for a lab only).

**Call decisions (loopback control API)**

- `GET /v1/decide`: what the TAS does with a call:
  - forward it, and where to;
  - bar it;
  - restrict the caller's identity;
  - send it to voicemail;
  - let call waiting apply.
- `GET /v1/simulate`: a dry run of the same decision, for a call that is not real: `caller`, `called`, `state` (`idle`, `busy`, `no-answer`, `not-reachable`, `unregistered`), and optionally `case=orig` (serve the caller's own services instead), `anonymous=1`, `video=1`, `hi` (a History-Info value) and `at` (an RFC 3339 time, for validity conditions). It answers with the decision exactly as `/v1/decide` would give it, the outcome in that state (an event diversion applied when the state is that event), and the rules that matched (`service/rule-id`). It runs `engine.Decide`, the function calls use, with the same lookup, and writes nothing. Write numbers as the TAS sees them: `+E.164` for a subscriber.
- `POST /v1/register`: registration state, for the not-registered and not-reachable conditions.
- `GET /v1/status`: the version, commit and schema the daemon runs (since v0.1.1), the database, documents, Ut bindings and counters. `GET /healthz`, `GET /metrics` (Prometheus).
- Voicemail:
  - `POST /v1/vm/hook` and `POST /v1/vm/rt/{op}`: the voicemail Asterisk's hooks and realtime lookups;
  - `GET /v1/vm/subscriptions`;
  - message-waiting indication by SIP NOTIFY, or by SMS through the node's SMSC (package `smsmwi`, SMPP).

## The compiled services view

The XML document stays authoritative: phones add rules the GUI form does not know, and those are kept. Next to it the store keeps `services_compiled`, one row per subscriber, written **in the same transaction as every change to the document** (Ut, the GUI and API, dialled feature codes, provisioning, rollback, backup restore; they all go through `store.Put`), and removed with the subscriber. A row holds:

- the standard services as columns, for queries: call forwarding on or off with its target for unconditional, busy, no reply, not reachable and not registered; the no-reply timer; barring (all incoming, all outgoing, anonymous call rejection); caller ID restriction; presentation services; call waiting; Do Not Disturb;
- `unsupported_json`: the rules with a condition the TAS cannot evaluate;
- `engine_json`: the rules in the form the engine decides from, so a call does not parse the XML.

The engine uses `engine_json` only while the row's version **and** document hash equal the document's. If the row is missing, stale (the document was changed by code that does not know the table, for example an older daemon after a rollback) or in a format this build does not read, it parses the XML as before and counts the fallback (`easyims_mmtel_decide_source_total{source="xml",reason="missing|stale|unreadable"}`). The decision is the same either way, which the tests check on the fuzz corpora and on generated documents.

At every start the daemon compiles, in the background, the documents that have no current row: idempotent, one transaction per subscriber, in IMSI order, so an interrupted run resumes. Every two minutes it repeats the pass, which repairs rows left stale by a writer that does not know the view. It logs the counts (`compiled services`: documents, compiled, already current, failed, orphans removed). A document that does not parse keeps no row and is listed in the log. `admin.Service.RebuildCompiled` does the same on request (with `force`, every row).

For the fleet, `admin.Service` reads the view without parsing any document, in IMSI order, a page at a time (`after` is the cursor, `Next` the next one):

- `WithCFU`: who has unconditional forwarding on;
- `ForwardingTo`: who forwards (any kind, active) to a number or URI, written in any usual form;
- `WithUnsupported`: who has rules the TAS cannot evaluate, with the rules named;
- `CompiledCounts`: how many documents have a current, a stale or no row.

`admin.Service.Simulate` is the dry run for a GUI, on the stored services.

## Packages

| Package | What it is |
|---|---|
| `xcap` | XCAP URIs, node selectors, the DOM with its limits, XCAP errors |
| `simservs` | The services document model: parse, check, the conditions, forms for the GUI |
| `engine` | The per-call decision from a services document and the call's facts |
| `store` | MySQL storage of documents, bindings and mailboxes; its own migrations |
| `admin` | The operator's view of a subscriber's services, as EasyIMS shows and edits it |
| `daemon` | The HTTP servers, configuration (`mmtel.yaml`), metrics and voicemail side |
| `vm` | Voicemail: mailboxes, PINs, message-waiting notifications |
| `conf` | The conference focus (Asterisk ARI) |
| `smsmwi` | Message-waiting indication by SMS over SMPP 3.4 |
| `cmd/easyims-mmtel` | The daemon |

## Build

```sh
make build            # bin/easyims-mmtel, CGO off, with the tag and commit
make check            # vet and race tests
# The store and admin tests also need a MariaDB; they are skipped without one:
#   MMTEL_TEST_DSN='user:password@tcp(127.0.0.1:3306)/' make check
# (the account must be able to create and drop databases named mmtel_t_*)
make fuzz             # the fuzz targets, 30 s each
bin/easyims-mmtel -version        # or -v
# easyims-mmtel v0.1.1 <40-hex commit> schema 1
```

The version and commit are set with `-ldflags "-X main.version=<tag> -X main.commit=<commit>"`. Go 1.27 or later; the module needs no cgo.

## Versions and compatibility

`daemon.Schema` is the version of `mmtel.yaml` and of the store's tables that a build reads. All tags `v0.N.x` read schema N:

- a change to the configuration, or a table change an older build of the same schema cannot live with, bumps the minor version (`v0.N+1.0`);
- a patch tag only fixes behaviour;
- rolling back within one minor version is always safe. A patch may add a table (`services_compiled` came in v0.1.2): the older daemon never reads or writes it, its migration run accepts the newer database, and a document it changes is simply parsed again by the newer one until the compiled row is rebuilt.

EasyIMS requires a version of this module in its `go.mod`. It renders `mmtel.yaml` for that version's schema and builds the daemon from the same tag. EasyManager offers only the tags whose schema matches what the IMS nodes render.

## How EasyIMS uses it

- EasyIMS links this module (its `go.mod`) for the packages it shares, and pins the daemon in `packaging/mmtel/source.env`. Both name the same tag, and a test keeps them equal.
- `install-mmtel.sh` on an IMS node runs as root. It installs the pinned Go toolchain (SHA-256 checked), fetches the tag, and refuses it unless the tag points at the pinned commit. It builds with CGO off into `/usr/lib/easyims/mmtel/<commit12>/` and keeps `current` and `previous` links. `/usr/bin/easyims-mmtel` is a link to the current build.
- It never goes below a newer patch of the same schema, and it switches back when the restart fails.
- It needs access to github.com, go.dev and proxy.golang.org. Without it, a pin install uses the build bundled in the EasyIMS release. A release install or upgrade (`install.sh --offline`) always uses the bundled build.
- The `easyims-mmtel` service reads `/etc/easyims-mmtel/mmtel.yaml`, which EasyIMS writes. In an HA pair it runs on the active node only; a standby has the build installed and the service stopped.
- Each node can upgrade or roll back this component alone with `POST /api/v1/system/mmtel/upgrade` and `/rollback`, as detached root jobs.
- EasyManager does the same for the pair (`POST /api/v1/ims/mmtel/upgrade`, **MMTel Server** in the IMS section of its console): it checks both nodes and the tag, upgrades the standby, then the active node in place with no Make Active (about 1 s of MMTel restart there), then checks again. It offers only tags whose schema matches what the IMS nodes render. A standby failure leaves the active node untouched.

See the [EasyIMS documentation](https://github.com/Easy5GCore/EasyIMS) for the services pages, the settings and the TAS.
