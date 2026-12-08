# Plan files

A plan is a JSON file. `loadline check plan.json` reads one and says what it
would do without sending anything.

```json
{
  "name": "browse",
  "description": "What the plan is for, shown in the panel.",
  "base": "http://127.0.0.1:8080",
  "headers": {"Accept": "application/json"},
  "timeout": "10s",
  "requests": [
    {"name": "list", "path": "/products?page={{int 1 20}}", "weight": 6},
    {"name": "buy", "method": "POST", "path": "/orders", "body": "{\"id\": {{seq}}}", "expect": [201]}
  ],
  "stages": [
    {"duration": "1m", "rate": 300, "ramp": true},
    {"duration": "2m", "rate": 300}
  ],
  "thresholds": ["p95 < 150ms", "errors < 0.5%"]
}
```

## Fields

| Field | Default | |
|---|---|---|
| `name` | file name | Shown everywhere. Unique within a plans directory. |
| `description` | | One or two sentences for the panel. |
| `base` | required | Scheme and host, and an optional path prefix. Must be loopback unless allowed with `-allow`. |
| `headers` | | Sent with every request. |
| `timeout` | `10s` | For a whole request, from sending to the last byte. At most `10m`. |
| `requests` | required | The mix; see below. |
| `stages` | required | How hard to push over time; see below. |
| `max_in_flight` | `1000` | Open model only: the most requests waiting for an answer at once. |
| `think` | `0s` | Closed model only: each user's pause between an answer and its next request. |
| `thresholds` | | Conditions for a pass. |
| `seed` | | Makes the mix and the template values the same every run. |

Durations are strings such as `"90s"` or `"1m30s"`; a bare number is read as
seconds. Unknown fields are an error, so a misspelled one is caught.

## Requests

| Field | Default | |
|---|---|---|
| `name` | method and path | Unique in the plan. |
| `method` | `GET` | |
| `path` | required | Appended to `base`; starts with `/` and may carry a query. |
| `headers` | | Added to the plan's headers, replacing any of the same name. |
| `body` | | Sent as is. Gets `Content-Type: application/json` if it looks like JSON and no type is set. |
| `weight` | `1` | Share of the mix, 1 to 1000. |
| `expect` | below 400 | Status codes that count as success. |

Paths, bodies and header values may hold placeholders:

| | |
|---|---|
| `{{seq}}` | the request's number in the run, from 1 |
| `{{int 1 500}}` | a whole number between the two, inclusive |
| `{{pick red green blue}}` | one of the words |
| `{{uuid}}` | a random version 4 UUID |
| `{{now}}` | the time in Unix milliseconds |

## Stages and the two models

Each stage sets either `rate` (requests a second) or `users`, never both, and
a plan uses one or the other throughout. A stage with `"ramp": true` moves in
a straight line from where the stage before it ended (or from zero) to its
own level; otherwise it jumps there. A stage with neither is a pause.

**Open model (`rate`).** Requests are sent on a schedule worked out from the
rate alone, however slow the answers are, the way independent visitors
arrive. When the target slows down, requests pile up, as they would at a
real service. Each request's latency counts from the moment it was due, not
the moment it was sent, so a client that falls behind cannot make a stall
look short. If `max_in_flight` requests are already waiting, the next one
waits for a free slot (its latency still counting); if it waits longer than
`timeout` it is dropped and counted as such.

**Closed model (`users`).** Each user sends a request, waits for the answer,
pauses for `think`, and sends the next. Throughput falls when the target
slows down, so this model shows how many users a service can serve rather
than how it copes with a rising arrival rate.

## Thresholds

`metric op value`, where `op` is `<`, `<=`, `>` or `>=`:

| Metric | Value | |
|---|---|---|
| `p50` `p75` `p90` `p95` `p99` `p99.9` `max` `mean` | a duration: `250ms`, `1.5s` | latency over the whole run |
| `errors` | a percentage: `1%` | failed requests, of those sent |
| `drops` | a percentage | dropped requests, of those due |
| `rps` | a number | answers a second over the run |

A run passes when it sent at least one request and every threshold holds.
`loadline run` exits 1 otherwise, and also when stopped early.

## What counts as failed

A request fails when it gets no answer (a timeout, a refused or reset
connection, one closed early, DNS or TLS trouble, or a target the guard
refused) or when its status is not in `expect`. Answers count in the second
they arrive; drops in the second they were due.
