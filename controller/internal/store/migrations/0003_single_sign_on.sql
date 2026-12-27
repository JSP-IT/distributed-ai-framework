-- Single sign-on: who the person is at the provider, and which sessions came from it.
alter table users add column oidc_subject text unique;
alter table sessions
    add column oidc_session text,
    add column id_token bytea; -- encrypted with the controller's secret key; only sessions from single sign-on have one
create index sessions_oidc_session on sessions (oidc_session) where oidc_session is not null;
