CREATE TABLE IF NOT EXISTS accounts (
  id            TEXT PRIMARY KEY,                       -- 'default' 或 'acct_<8hex>'
  label         TEXT NOT NULL,
  enabled       INTEGER NOT NULL DEFAULT 1,             -- 1 启用（占活跃槽位），0 停用（无未决任务不启浏览器，有则只读槽位）
  priority      INTEGER NOT NULL DEFAULT 100,           -- 数字越小越优先
  proxy_url     TEXT NOT NULL DEFAULT '',               -- 空串回退 MIDJOURNEY_DEFAULT_PROXY
  policy_json   TEXT NOT NULL,                          -- 第 8.1 节账号级策略（白皮书）
  pause_json    TEXT NOT NULL DEFAULT '{}',             -- {holds:{manual?,human_operating?}, blocks:{<reason>:{since,until,call_id}}}，第 7.4 节
  throttle_json TEXT NOT NULL DEFAULT '{}',             -- {last_submit_at, penalty_seconds, consecutive_429, day, day_count}
  cached_json   TEXT NOT NULL DEFAULT '{}',             -- {mj_user_id, email_masked, plan_type, can_relax, can_private, egress_ip, egress_region, refreshed_at}
  epoch         INTEGER NOT NULL DEFAULT 0,             -- 计数重置代次
  revision      INTEGER NOT NULL DEFAULT 1,
  archived_at   TEXT,                                   -- 非空即已归档，不再参与任何查询以外的操作
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
  key        TEXT PRIMARY KEY,                           -- desktop|binding
  value_json TEXT NOT NULL,                              -- desktop: {open, focus_account_id, opened_by, opened_at}；binding: {organization_id}
  revision   INTEGER NOT NULL DEFAULT 1,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS calls (
  call_id             TEXT PRIMARY KEY,
  organization_id     TEXT NOT NULL,
  idempotency_key     TEXT NOT NULL,
  request_hash        TEXT NOT NULL,
  domain_task_id      TEXT NOT NULL,
  project_id          TEXT NOT NULL,
  user_id             TEXT NOT NULL,
  source              TEXT NOT NULL DEFAULT 'image-mcp',
  account_id          TEXT NOT NULL REFERENCES accounts(id),
  account_pinned      INTEGER NOT NULL DEFAULT 0,        -- 1 调用方指定账号，不改派
  requested_account   TEXT,                              -- 调用方原始 channel_account_id，未指定为 NULL
  capability_id       TEXT NOT NULL,
  model_id            TEXT NOT NULL,
  speed               TEXT NOT NULL,                     -- relax|fast|turbo
  state               TEXT NOT NULL,                     -- queued|submitting|running|succeeded|failed|acceptance_unknown|cancelled
  accepted            INTEGER,                           -- 1|0|NULL
  reason_code         TEXT NOT NULL DEFAULT '',
  provider_job_id     TEXT NOT NULL DEFAULT '',
  parent_job_id       TEXT NOT NULL DEFAULT '',
  budget_limit        TEXT NOT NULL DEFAULT '',
  budget_estimate     TEXT NOT NULL DEFAULT '',
  settlement_amount   TEXT NOT NULL DEFAULT '',
  settlement_source   TEXT NOT NULL DEFAULT 'estimate',
  params_json         TEXT NOT NULL,                     -- 已规范化参数，不含提示词正文
  validation_run      INTEGER NOT NULL DEFAULT 0,        -- 1 首验受控调用（白皮书第 9.3 节）
  gallery_hidden      INTEGER NOT NULL DEFAULT 0,        -- 1 已从我的作品视图移出（保留调用、成片与审计台账）
  resubmit_of         TEXT REFERENCES calls(call_id),    -- 人工允许重提后的新调用指向原调用
  revision            INTEGER NOT NULL DEFAULT 1,        -- 对账与状态迁移比较更新
  created_at          TEXT NOT NULL,
  submitted_at        TEXT,
  finished_at         TEXT,
  UNIQUE (organization_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS calls_state ON calls(state, created_at);
CREATE INDEX IF NOT EXISTS calls_account ON calls(account_id, state, created_at);

CREATE TABLE IF NOT EXISTS call_inputs (
  call_id   TEXT NOT NULL REFERENCES calls(call_id),
  role      TEXT NOT NULL,                               -- image_prompt|source|mask
  ordinal   INTEGER NOT NULL,
  sha256    TEXT NOT NULL,
  path      TEXT NOT NULL,                               -- /data/midjourney/calls/<call_id>/inputs/，归调用所有
  PRIMARY KEY (call_id, role, ordinal)
);

CREATE TABLE IF NOT EXISTS call_outputs (
  call_id   TEXT NOT NULL REFERENCES calls(call_id),
  idx       INTEGER NOT NULL,                            -- 1..4，放大结果为 1
  kind      TEXT NOT NULL,                               -- cell|upscale
  sha256    TEXT NOT NULL,
  mime      TEXT NOT NULL,
  width     INTEGER NOT NULL,
  height    INTEGER NOT NULL,
  path      TEXT NOT NULL,                               -- /data/midjourney/calls/<call_id>/outputs/，归调用所有
  PRIMARY KEY (call_id, idx)
);

CREATE TABLE IF NOT EXISTS prompt_vault (
  call_id    TEXT PRIMARY KEY REFERENCES calls(call_id),
  prompt     TEXT NOT NULL,                              -- 只供提交与对账使用
  expires_at TEXT                                        -- 非终态为 NULL；进入终态的同一事务写 finished_at + 24h
);

CREATE TABLE IF NOT EXISTS operations (
  operation_id    TEXT PRIMARY KEY,
  organization_id TEXT NOT NULL,
  kind            TEXT NOT NULL,                         -- account_create|takeover|action|desktop_focus|reconcile
  request_hash    TEXT NOT NULL,
  result_json     TEXT NOT NULL,                         -- 首次执行的响应，原样返回
  created_at      TEXT NOT NULL                          -- 保留 7 天
);

CREATE TABLE IF NOT EXISTS validation_quota (                         -- 首验次数原子计数（白皮书第 9.3 节）
  config_digest TEXT NOT NULL,                           -- first_validation_digest
  capability_id TEXT NOT NULL,
  used          INTEGER NOT NULL DEFAULT 0,
  max_calls     INTEGER NOT NULL,
  PRIMARY KEY (config_digest, capability_id)
);

CREATE TABLE IF NOT EXISTS audit_log (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  at          TEXT NOT NULL,
  account_id  TEXT,                                      -- 渠道级操作为 NULL
  actor       TEXT NOT NULL,                             -- Studio 用户 ID 或 system
  action      TEXT NOT NULL,                             -- account_create|account_update|account_archive|pause|resume|takeover_start|takeover_end|desktop_open|desktop_close|desktop_focus|policy_update|egress_update|reassign|reconcile|slot_start|slot_stop|browser_restart
  detail_json TEXT NOT NULL                              -- 新旧值，已脱敏
);
CREATE INDEX IF NOT EXISTS audit_account ON audit_log(account_id, at);
