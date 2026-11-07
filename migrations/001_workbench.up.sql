CREATE TABLE agent_runs (
  tenant_id VARCHAR(64) NOT NULL,
  run_id VARCHAR(64) NOT NULL,
  user_id VARCHAR(128) NOT NULL,
  kind VARCHAR(32) NOT NULL,
  status VARCHAR(32) NOT NULL,
  idempotency_key VARCHAR(128) NOT NULL,
  input_json JSON NOT NULL,
  output_json JSON NULL,
  prompt_tokens BIGINT NOT NULL DEFAULT 0,
  completion_tokens BIGINT NOT NULL DEFAULT 0,
  total_tokens BIGINT NOT NULL DEFAULT 0,
  cost DOUBLE NOT NULL DEFAULT 0,
  failure_kind VARCHAR(64) NOT NULL DEFAULT '',
  version BIGINT UNSIGNED NOT NULL DEFAULT 1,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  started_at DATETIME(6) NULL,
  finished_at DATETIME(6) NULL,
  PRIMARY KEY (tenant_id, run_id),
  UNIQUE KEY agent_runs_tenant_idempotency (tenant_id, idempotency_key),
  KEY agent_runs_status (status, updated_at)
);

CREATE TABLE agent_steps (
  tenant_id VARCHAR(64) NOT NULL,
  run_id VARCHAR(64) NOT NULL,
  step_id VARCHAR(128) NOT NULL,
  kind VARCHAR(64) NOT NULL,
  status VARCHAR(32) NOT NULL,
  input_ref VARCHAR(512) NOT NULL DEFAULT '',
  output_ref VARCHAR(512) NOT NULL DEFAULT '',
  evidence_json JSON NULL,
  latency_ms BIGINT NOT NULL DEFAULT 0,
  prompt_tokens BIGINT NOT NULL DEFAULT 0,
  completion_tokens BIGINT NOT NULL DEFAULT 0,
  total_tokens BIGINT NOT NULL DEFAULT 0,
  cost DOUBLE NOT NULL DEFAULT 0,
  error_kind VARCHAR(64) NOT NULL DEFAULT '',
  PRIMARY KEY (tenant_id, run_id, step_id),
  CONSTRAINT agent_steps_run_fk FOREIGN KEY (tenant_id, run_id) REFERENCES agent_runs (tenant_id, run_id) ON DELETE CASCADE
);

CREATE TABLE agent_events (
  event_id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
  tenant_id VARCHAR(64) NOT NULL,
  run_id VARCHAR(64) NOT NULL,
  sequence BIGINT UNSIGNED NOT NULL,
  type VARCHAR(64) NOT NULL,
  data_json JSON NULL,
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (event_id),
  UNIQUE KEY agent_events_run_sequence (tenant_id, run_id, sequence),
  CONSTRAINT agent_events_run_fk FOREIGN KEY (tenant_id, run_id) REFERENCES agent_runs (tenant_id, run_id) ON DELETE CASCADE
);

CREATE TABLE tool_approvals (
  tenant_id VARCHAR(64) NOT NULL,
  approval_id VARCHAR(64) NOT NULL,
  run_id VARCHAR(64) NOT NULL,
  status VARCHAR(32) NOT NULL,
  expected_version BIGINT NOT NULL DEFAULT 0,
  approver VARCHAR(128) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL,
  expires_at DATETIME(6) NOT NULL,
  decided_at DATETIME(6) NULL,
  PRIMARY KEY (tenant_id, approval_id),
  KEY tool_approvals_run (tenant_id, run_id),
  CONSTRAINT tool_approvals_run_fk FOREIGN KEY (tenant_id, run_id) REFERENCES agent_runs (tenant_id, run_id) ON DELETE CASCADE
);

CREATE TABLE knowledge_documents (
  tenant_id VARCHAR(64) NOT NULL,
  doc_id VARCHAR(128) NOT NULL,
  version VARCHAR(64) NOT NULL,
  title VARCHAR(512) NOT NULL,
  metadata_json JSON NULL,
  embedding_ref VARCHAR(512) NOT NULL DEFAULT '',
  created_at DATETIME(6) NOT NULL,
  PRIMARY KEY (tenant_id, doc_id, version)
);
