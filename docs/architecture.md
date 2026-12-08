# How loadline is put together

```
cmd/loadline         run, check, compare, serve, target
internal/plan        plan files: requests, stages, templates, thresholds
internal/guard       which hosts may be loaded
internal/engine      sends the load and measures it; also simulates it
internal/hist        log-linear latency histogram
internal/report      text, Markdown and JSON; comparisons
internal/store       finished runs, one JSON file each
internal/target      the pretend shop
internal/demo        the demo's plans and invented history
internal/server      the panel: JSON API, event stream, embedded page
```

## A run

`engine.Run` checks the plan's base address with the guard, builds an HTTP
client whose dialer repeats the check on every connection, and starts one
of two loops.

The open loop walks a list of due times. `plan.Next` gives the next one by
adding up the rate from the last due time until it comes to one request, so
ramps that start from zero and pauses between stages come out right. The
loop sleeps until a request is due, takes a slot from a pool of
`max_in_flight`, and hands the request to a goroutine. If it falls behind,
it sends the late requests straight away; their due times do not move.

The closed loop checks ten times a second how many users the plan wants and
starts or stops user goroutines to match.

Each request is timed three ways: latency from its due time to the last byte
of the answer, service time from the moment it was sent, and time to the
first byte. `httptrace` notes whether the connection was reused. The body is
read and thrown away, up to 64 MB.

## Measuring

`engine.Recorder` keeps a histogram per second and one for the whole run,
per request name and overall, with counts of statuses and error classes.
`hist.H` is log-linear: values below 128 microseconds are exact, and above
that each doubling is split into 64 buckets, so any value is within about
1.5% and an hour of latencies fits in 2048 counters. Histograms merge by
adding counters, which keeps per-second and whole-run figures cheap to hold
together.

Once a second a ticker reads the second that just ended and reports it; the
panel draws those ticks as they arrive. When the run ends the recorder
builds the summary: percentiles, the percentile spectrum, per-second rows,
per-request figures and the thresholds.

## Simulation

`engine.Simulate` runs the same plan on a virtual clock against a model of a
target instead of a network, and feeds the same recorder, so its summaries
look exactly like real ones. Arrivals are random (exponential gaps through
`plan.Next`), and a heap of answer times gives the number of requests in
flight. The demo uses it to invent ten days of history in under a second,
with `target.Model` deciding each answer.

## The pretend shop

`target.Model` draws an answer time from a log-normal around each route's
median, adds an occasional slow tail, slows everything as more requests are
in flight, makes requests past its capacity wait their turn, and sheds load
with 503s once overloaded. `target.Server` serves the same model over HTTP
by sleeping for the drawn time.

## The panel

`server.Runner` runs one plan at a time in the background, keeps the ticks
of the run in progress and publishes events (`started`, `tick`, `finished`,
`failed`) to subscribers; `/api/stream` turns them into server-sent events.
A finished run goes into the store, which writes it to the runs directory
atomically and keeps the newest 200.

The page is four views in plain JavaScript (`app.js`) with a small SVG
drawing library (`chart.js`), embedded in the binary and served under a
content security policy with nothing inline.
