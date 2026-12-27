-- The role auditor: reads as a viewer does, and also the audit log, the people and the API tokens.
alter table users drop constraint users_role_check, add constraint users_role_check check (role in ('admin', 'operator', 'auditor', 'viewer'));
alter table api_tokens drop constraint api_tokens_role_check, add constraint api_tokens_role_check check (role in ('admin', 'operator', 'auditor', 'viewer'));
