-- +goose Up
-- The compiled view of services.doc (ADR: XCAP/Ut refactor, phase 2): one
-- row per subscriber, written in the same transaction as every document
-- change. The document stays authoritative. A row is used only while its
-- version AND etag equal the document's, so a document changed by code
-- that does not know this table (an older daemon after a rollback) is
-- parsed as before until the compiled row is rebuilt. Purely additive: an
-- older daemon never reads or writes it.
CREATE TABLE services_compiled (
  imsi CHAR(15) NOT NULL PRIMARY KEY,
  version INT UNSIGNED NOT NULL,
  etag CHAR(16) NOT NULL,
  format SMALLINT UNSIGNED NOT NULL,
  msisdn VARCHAR(20) NOT NULL DEFAULT '',
  dnd TINYINT(1) NOT NULL DEFAULT 0,
  cfu_on TINYINT(1) NOT NULL DEFAULT 0,
  cfu_target VARCHAR(255) NOT NULL DEFAULT '',
  cfb_on TINYINT(1) NOT NULL DEFAULT 0,
  cfb_target VARCHAR(255) NOT NULL DEFAULT '',
  cfnry_on TINYINT(1) NOT NULL DEFAULT 0,
  cfnry_target VARCHAR(255) NOT NULL DEFAULT '',
  cfnrc_on TINYINT(1) NOT NULL DEFAULT 0,
  cfnrc_target VARCHAR(255) NOT NULL DEFAULT '',
  cfnl_on TINYINT(1) NOT NULL DEFAULT 0,
  cfnl_target VARCHAR(255) NOT NULL DEFAULT '',
  no_reply_s INT UNSIGNED NOT NULL DEFAULT 0,
  icb_on TINYINT(1) NOT NULL DEFAULT 0,
  ocb_on TINYINT(1) NOT NULL DEFAULT 0,
  acr_on TINYINT(1) NOT NULL DEFAULT 0,
  oir_restricted TINYINT(1) NOT NULL DEFAULT 0,
  oip_on TINYINT(1) NOT NULL DEFAULT 0,
  tip_on TINYINT(1) NOT NULL DEFAULT 0,
  tir_on TINYINT(1) NOT NULL DEFAULT 0,
  cw_on TINYINT(1) NOT NULL DEFAULT 0,
  unsupported_count INT UNSIGNED NOT NULL DEFAULT 0,
  unsupported_json MEDIUMTEXT NOT NULL,
  engine_json MEDIUMTEXT NOT NULL,
  compiled_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  KEY services_compiled_cfu (cfu_on, imsi),
  KEY services_compiled_unsupported (unsupported_count, imsi)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE services_compiled;
