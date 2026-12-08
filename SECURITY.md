# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
[security advisories](https://github.com/betulaydurmuss/loadline/security/advisories/new)
rather than a public issue.

## Where load goes

A load tester is a way to flood a server, so loadline sends load to this
machine unless told otherwise.

- A plan's base address must be loopback (`localhost`, `127.0.0.0/8`,
  `::1`). Anything else is refused before a request is sent, unless it is
  named with `-allow` as a host name, an address or a CIDR range. `*` and
  `0.0.0.0/0` are refused as allow entries.
- The check is repeated on every connection, after name resolution, so a
  name that resolves somewhere else is refused too. A host allowed by name
  may resolve to any address.
- Redirects are followed only to allowed targets, and at most ten.
- Rates are capped at 100 000 requests a second, 10 000 users and 24 hours
  per plan, and the open model never has more than `max_in_flight`
  requests waiting.
- Proxies from the environment are ignored; requests go straight to the
  target.

## The panel

- It listens on `127.0.0.1:8749`. An address outside loopback needs
  `-listen-any`, and then also a token (`-token` or `$LOADLINE_TOKEN`),
  because the panel can start load.
- With a token set, every API request must carry it as a bearer header or a
  `token` query parameter, compared in constant time. `/healthz` is the only
  open route.
- Starting, stopping and deleting runs need an `X-Loadline-Action` header,
  which a page on another site cannot add, and are refused entirely with
  `-read-only`. Only plans already in the plans directory can be started;
  the panel cannot create or edit a plan.
- Pages are served under a strict content security policy: scripts and
  styles come from the binary itself, nothing inline, no third-party hosts.

## The pretend shop

`loadline target` and the demo answer with invented data after invented
delays. They keep no state beyond counters and listen on loopback unless
told otherwise.
