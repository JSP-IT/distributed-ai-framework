# Single sign-on

People can sign in with the accounts of an OpenID Connect provider, such as Keycloak. It is off by default: without
`OIDC_ISSUER` the console has its own people and passwords. Tokens of programs work the same way in both cases.

Tested with Keycloak 26. Another provider works if it puts the roles into the same claim.

## Settings of the controller

```
DAF_PUBLIC_URL=https://daf.example.com
OIDC_ISSUER=https://auth.example.com/realms/example
OIDC_CLIENT_ID=distributed-ai-framework
OIDC_CLIENT_SECRET=…            # or OIDC_CLIENT_SECRET_FILE
OIDC_PROVIDER_NAME=Example      # optional
AUTH_LOCAL_LOGIN=false          # optional, after single sign-on works
```

[All of them](configuration.md#controller). The browser and the controller must both reach the provider at the address of
`OIDC_ISSUER`. The controller starts also when the provider does not answer yet.

## Settings of Keycloak

1. **Clients → Create client:** type *OpenID Connect*, client ID `distributed-ai-framework`. Turn *Client authentication*
   on and leave only *Standard flow*.
2. Addresses, with your own `DAF_PUBLIC_URL`:
   - *Valid redirect URIs:* `https://daf.example.com/auth/oidc/callback`
   - *Valid post logout redirect URIs:* `https://daf.example.com/`
3. **Credentials:** copy the client secret to `OIDC_CLIENT_SECRET`.
4. **Advanced:** *Proof Key for Code Exchange Code Challenge Method* `S256`.
5. **Settings → Logout settings:** *Front channel logout* off, *Backchannel logout URL*
   `https://daf.example.com/auth/oidc/backchannel-logout` (or an address inside your network), *Backchannel logout session
   required* on.
6. **Roles:** make `viewer`, `auditor`, `operator` and `admin` ([who may do what](api.md#access)).
7. **Client scopes → distributed-ai-framework-dedicated → Add mapper → By configuration → User Client Role:** client ID
   `distributed-ai-framework`, token claim name `resource_access.distributed-ai-framework.roles`, *Multivalued* on, *Add
   to ID token* on. Without this the console says that you have no access, because Keycloak puts the roles only into the
   access token by default.
8. Give the roles to people, or to groups whose members get them.

## How it works

- **Sign-in:** authorization code with PKCE, `state` and `nonce`. `/auth/oidc/login?next=/jobs` is a link that leads
  through the sign-in to a page. `lang=fi` or `lang=en` in it sets the person's language.
- **Role:** `resource_access.<client id>.roles` of the ID token. Large and small letters are the same. Of several roles
  the last one in the order viewer, auditor, operator, admin counts, and unknown names are ignored. Someone without a
  role is not let in.
- **People:** the first sign-in makes an account. If the email address belongs to an account here, that account is used,
  but only when the provider says that the address has been verified. The name and the role are updated at every sign-in,
  so a role that you change in the console lasts only until the next one. A new role from the provider also takes effect
  at the next sign-in. An account that you close in the console stays closed.
- **Email address:** a new address is taken into use only when the provider has verified it; until then the account keeps
  the earlier one. When someone with a new identity at the provider gets an account that was already linked, for example
  a person who was made there again, the account's earlier sessions end and its password is removed.
- **Session:** 12 hours, as with a password. Closing an account at the provider does not end a session that is open
  here: end the person's sessions there too, or close the account in the console.
- **Both ways in use:** an account that had a password before single sign-on keeps it. Closing the person's account at
  the provider does not close this way in, so close the account in the console too, or set `AUTH_LOCAL_LOGIN=false`.
- **Sign-out:** ends the session here and at the provider. When a session ends at the provider, or an administrator ends
  it there, the provider tells the controller, and also the pages that are open go back to the sign-in.
- **Only single sign-on** (`AUTH_LOCAL_LOGIN=false`): the sign-in page leads straight to the provider, and people and
  passwords cannot be added in the console. `DAF_ADMIN_EMAIL` is not used, and `dafctl` needs a token. Check first that
  someone gets the role `admin` from the provider. If the provider is lost, set the value back to `true` and use an
  account with a password, or make one with `daf-controller create-admin`.
