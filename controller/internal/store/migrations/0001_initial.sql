-- PostgreSQL 18 or newer (uuidv7).

create table secrets (
    name  text primary key,
    value bytea not null -- encrypted with the controller's secret key
);

create table users (
    id            uuid primary key default uuidv7(),
    email         text not null,
    display_name  text not null,
    password_hash text not null,
    role          text not null check (role in ('admin', 'operator', 'viewer')),
    language      text not null default 'en' check (language in ('en', 'fi')),
    disabled      boolean not null default false,
    created_at    timestamptz not null default now(),
    last_login_at timestamptz
);
create unique index users_email on users (lower(email));

create table sessions (
    token_hash bytea primary key,
    user_id    uuid not null references users on delete cascade,
    created_at timestamptz not null default now(),
    expires_at timestamptz not null
);
create index sessions_user on sessions (user_id);

create table api_tokens (
    id                 uuid primary key default uuidv7(),
    name               text not null,
    token_hash         bytea not null unique,
    role               text not null check (role in ('admin', 'operator', 'viewer')),
    max_classification text not null default 'internal',
    created_by         text not null,
    created_at         timestamptz not null default now(),
    expires_at         timestamptz,
    last_used_at       timestamptz,
    revoked_at         timestamptz
);

create table nodes (
    id           uuid primary key default uuidv7(),
    name         text not null,
    status       text not null default 'active' check (status in ('active', 'revoked')),
    labels       jsonb not null default '{}',
    policy       jsonb not null default '{}',
    capabilities jsonb not null default '{}',
    limits       jsonb not null default '{}',
    node_status  jsonb not null default '{}',
    consent_by   text not null default '',
    approved_by  text not null default '',
    enrolled_at  timestamptz not null default now(),
    last_seen_at timestamptz,
    revoked_at   timestamptz
);
create unique index nodes_name on nodes (lower(name)) where status = 'active';

create table node_certificates (
    serial      text primary key,
    node_id     uuid not null references nodes on delete cascade,
    fingerprint text not null,
    status      text not null check (status in ('issued', 'active', 'replaced', 'revoked')),
    not_before  timestamptz not null,
    not_after   timestamptz not null,
    created_at  timestamptz not null default now()
);
create index node_certificates_node on node_certificates (node_id);

create table enrollment_tokens (
    id         uuid primary key default uuidv7(),
    label      text not null,
    token_hash bytea not null unique,
    created_by text not null,
    created_at timestamptz not null default now(),
    expires_at timestamptz not null,
    used_at    timestamptz,
    revoked_at timestamptz
);

create table enrollments (
    id              uuid primary key default uuidv7(),
    token_id        uuid not null references enrollment_tokens,
    node_name       text not null,
    csr_pem         text not null,
    key_fingerprint text not null,
    capabilities    jsonb not null default '{}',
    consent_by      text not null,
    remote_address  text not null,
    poll_hash       bytea not null,
    status          text not null default 'pending' check (status in ('pending', 'approved', 'rejected')),
    node_id         uuid references nodes,
    certificate_pem text not null default '',
    decided_by      text not null default '',
    decided_at      timestamptz,
    created_at      timestamptz not null default now()
);

create table node_metrics (
    node_id         uuid not null references nodes on delete cascade,
    at              timestamptz not null,
    cpu_percent     real not null,
    memory_used_mb  integer not null,
    memory_total_mb integer not null,
    gpu_percent     real not null,
    latency_ms      real not null,
    temperature_c   real,
    running_tasks   integer not null,
    network_mb      real not null,
    primary key (node_id, at)
);
create index node_metrics_at on node_metrics (at);

create table workloads (
    name        text not null,
    version     text not null,
    definition  bytea not null, -- the exact bytes that are signed
    signature   bytea,
    status      text not null check (status in ('draft', 'approved', 'disabled')),
    builtin     boolean not null default false,
    created_by  text not null,
    created_at  timestamptz not null default now(),
    approved_by text not null default '',
    approved_at timestamptz,
    primary key (name, version)
);

create table jobs (
    id              uuid primary key default uuidv7(),
    name            text not null,
    mode            text not null check (mode in ('batch', 'pipeline')),
    spec            jsonb not null, -- stages with fixed workload versions and parameters; no inputs
    priority        smallint not null check (priority between 0 and 9),
    classification  text not null,
    allow_external  boolean not null default false,
    discard_inputs  boolean not null default false,
    status          text not null default 'queued'
                    check (status in ('queued', 'running', 'succeeded', 'partial', 'failed', 'cancelled')),
    submitted_by    text not null,
    idempotency_key text,
    request_hash    bytea not null,
    item_count      integer not null,
    summary         jsonb,
    created_at      timestamptz not null default now(),
    started_at      timestamptz,
    finished_at     timestamptz
);
create unique index jobs_idempotency on jobs (submitted_by, idempotency_key) where idempotency_key is not null;
create index jobs_created on jobs (created_at desc);
create index jobs_open on jobs (status) where status in ('queued', 'running');

create table job_items (
    job_id     uuid not null references jobs on delete cascade,
    item_index integer not null,
    item_id    text not null,
    input      jsonb, -- null after the job when it asked to discard its inputs
    primary key (job_id, item_index)
);

create table tasks (
    id              uuid primary key default uuidv7(),
    job_id          uuid not null references jobs on delete cascade,
    stage           text not null,
    item_index      integer, -- null for a stage that runs once for the whole job
    status          text not null
                    check (status in ('blocked', 'queued', 'leased', 'running', 'succeeded', 'failed', 'skipped', 'cancelled')),
    pending         integer not null default 0, -- dependencies that are not finished yet
    input           jsonb,
    result          jsonb,
    error_code      text not null default '',
    error_message   text not null default '',
    failures        integer not null default 0,
    losses          integer not null default 0,
    attempt_count   integer not null default 0,
    avoid_nodes     uuid[] not null default '{}',
    lease_id        uuid,
    not_before      timestamptz not null default now(),
    queued_at       timestamptz not null default now(),
    finished_at     timestamptz,
    unique nulls not distinct (job_id, stage, item_index)
);
create index tasks_queued on tasks (queued_at) where status = 'queued';
create index tasks_open on tasks (job_id) where status in ('blocked', 'queued', 'leased', 'running');

-- One row for each time a node got a task. The id is the lease.
create table attempts (
    id               uuid primary key,
    task_id          uuid not null references tasks on delete cascade,
    job_id           uuid not null references jobs on delete cascade,
    node_id          uuid not null references nodes,
    number           integer not null,
    workload         text not null,
    status           text not null
                     check (status in ('leased', 'running', 'succeeded', 'failed', 'lost', 'timed_out', 'rejected', 'released', 'cancelled')),
    memory_mb        integer not null,
    leased_at        timestamptz not null default now(),
    started_at       timestamptz,
    finished_at      timestamptz,
    lease_expires_at timestamptz not null,
    deadline_at      timestamptz not null,
    error_code       text not null default '',
    error_message    text not null default '',
    metrics          jsonb
);
create index attempts_open on attempts (node_id) where status in ('leased', 'running');
create index attempts_task on attempts (task_id);
create index attempts_leased on attempts (leased_at desc);

create table notifications (
    id              uuid primary key default uuidv7(),
    kind            text not null,
    severity        text not null check (severity in ('info', 'warning', 'error')),
    params          jsonb not null default '{}',
    node_id         uuid references nodes on delete cascade,
    job_id          uuid references jobs on delete cascade,
    created_at      timestamptz not null default now(),
    acknowledged_by text not null default '',
    acknowledged_at timestamptz
);
create index notifications_open on notifications (created_at desc) where acknowledged_at is null;

create table audit_log (
    id      uuid primary key default uuidv7(),
    at      timestamptz not null default now(),
    actor   text not null,
    action  text not null,
    target  text not null default '',
    detail  jsonb not null default '{}',
    address text not null default ''
);

create function audit_log_is_final() returns trigger language plpgsql as $$
begin
    raise exception 'the audit log cannot be changed';
end $$;
create trigger audit_log_is_final before update or delete on audit_log
    for each row execute function audit_log_is_final();
create trigger audit_log_is_not_truncated before truncate on audit_log
    for each statement execute function audit_log_is_final();
