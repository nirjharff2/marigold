# Security policy

## Supported versions

Marigold is pre-release. Security fixes land on `main` only; there are no
maintained release branches yet.

| Version | Supported |
|---|---|
| `main` | yes |

## Reporting a vulnerability

**Do not open a public issue, discussion or pull request for a vulnerability.**

Report it privately through GitHub:
[Report a vulnerability](https://github.com/nirjharff2/marigold/security/advisories/new).
If you cannot use GitHub, email nirjharff2@gmail.com with the subject
`[marigold security]`.

Please include:

- the affected component (for example the fact vault, authentication, the HTTP
  edge, the job queue, the render pipeline);
- the commit you tested;
- steps to reproduce or a proof of concept;
- the impact as you understand it.

Do not include real personal data. Use made-up names and dates in any example.

## What to expect

- Acknowledgement of your report within 7 days.
- An assessment and, where confirmed, a plan for a fix.
- Coordinated disclosure: a GitHub security advisory is published once a fix is
  on `main`, crediting you unless you prefer otherwise.

## Scope

Of particular interest:

- disclosure of fact values (names, dates, venues) outside the encrypted
  `facts` table, including through logs, errors, events or rendered output;
- bypass of authentication, tenancy or authorisation checks;
- SQL injection or any query not bound by tenancy predicates;
- path traversal through file names a tenant or agent can choose;
- tampering with a locked document version or a gate decision.
