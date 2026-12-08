<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/wordmark-dark.svg">
    <img src="docs/assets/wordmark-light.svg" alt="loadline" width="460">
  </picture>
</p>

<p align="center">
  <a href="https://github.com/betulaydurmuss/loadline/actions/workflows/ci.yml"><img src="https://github.com/betulaydurmuss/loadline/actions/workflows/ci.yml/badge.svg" alt="ci"></a>
  <a href="https://github.com/betulaydurmuss/loadline/actions/workflows/codeql.yml"><img src="https://github.com/betulaydurmuss/loadline/actions/workflows/codeql.yml/badge.svg" alt="codeql"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/go-1.25-00add8" alt="go 1.25"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="MIT"></a>
</p>

loadline puts an HTTP service under a planned load and tells you how it held
up. A plan says which requests to send and in what mix, how hard to push
over time and what counts as a pass. loadline follows it, measures every
answer, and gives you percentiles, a second-by-second record, a pass or
fail and a comparison with the last run. A small panel lets you start plans
and watch them live.

It measures latency the honest way: in the open model each request is timed
from the moment it was due, so a server that stalls cannot make the stall
look short by slowing the client down. And it sends load only to this
machine unless you name another host.

One binary, no dependencies.

![A run in the panel](docs/screenshots/run.png)

## Quick start

```sh
go install github.com/betulaydurmuss/loadline/cmd/loadline@latest

loadline target &                                   # a pretend shop on 127.0.0.1:8750
loadline run -url http://127.0.0.1:8750/products -rate 300 -duration 30s
loadline run plan.json                              # follow a plan; exit 1 if it fails
loadline serve -demo                                # the panel on http://127.0.0.1:8749/
```

## A run

```
$ loadline run -url http://127.0.0.1:8750/products -rate 300 -duration 4s -ramp 2s
loadline: 127.0.0.1:8750, open model, 6s against http://127.0.0.1:8750 (ctrl-c stops early)
    1s  rate    75/s  done     39  p95   29.1ms  p99   32.3ms  failed    0  dropped    0  in flight 3
    2s  rate   225/s  done    222  p95   30.1ms  p99   60.2ms  failed    0  dropped    0  in flight 6
    3s  rate   300/s  done    301  p95   30.8ms  p99   45.8ms  failed    0  dropped    0  in flight 4
...

127.0.0.1:8750  open model  http://127.0.0.1:8750  6.0s

requests     1467 (243.9/s)   ok 1467   failed 0 (0%)   dropped 0
latency      p50 15.8ms  p90 26.8ms  p95 31.1ms  p99 52.0ms  p99.9 94.7ms  max 190.4ms
service      p50 15.3ms  p90 26.0ms  p95 30.6ms  p99 51.5ms  p99.9 94.7ms  max 190.2ms
first byte   p50 15.2ms  p95 30.6ms  p99 51.5ms
statuses     200 1467
received     3.4 MB over 5 new and 1462 reused connections

PASS
```

`-format markdown` writes a summary for a pull request, `-format json` the
whole result, and `-out result.json` keeps it for `loadline compare`.

## Plans

```json
{
  "name": "browse",
  "base": "http://127.0.0.1:8080",
  "requests": [
    {"name": "list", "path": "/products?page={{int 1 20}}", "weight": 6},
    {"name": "one", "path": "/products/{{int 1 500}}", "weight": 10, "expect": [200, 404]},
    {"name": "buy", "method": "POST", "path": "/orders", "body": "{\"id\": {{seq}}}", "expect": [201]}
  ],
  "stages": [
    {"duration": "1m", "rate": 300, "ramp": true},
    {"duration": "2m", "rate": 300}
  ],
  "thresholds": ["p95 < 150ms", "p99 < 400ms", "errors < 0.5%"]
}
```

- **Two models.** Stages with a `rate` send requests on a schedule whatever
  the answers do, the way independent visitors arrive. Stages with `users`
  keep that many users busy, each waiting for its answer and an optional
  think time before the next request.
- **Ramps, steps and pauses**, in any order.
- **A weighted mix** of requests, with `{{seq}}`, `{{int a b}}`,
  `{{pick ...}}`, `{{uuid}}` and `{{now}}` in paths, bodies and headers.
- **Thresholds** on any percentile, the mean, the maximum, the error and
  drop rates and the throughput.

Everything a plan can say is in [docs/plans.md](docs/plans.md);
`loadline check plan.json` reads one and says what it would do.

## Comparing runs

```
$ loadline compare before.json after.json
browse 20261201-073500-17e344 -> browse 20261204-071300-17e348  (tolerance 10%)

metric   before   after     change
p50      6.69ms   60.2ms    +799.6%   worse
p95      46.8ms   156.7ms   +234.4%   worse
p99      111.1ms  309.2ms   +178.3%   worse
rps      250.0    249.0     -0.3%
errors   0%       24.1%     new       worse
...

REGRESSED
```

It exits 1 on a regression, so a pipeline can fail on one.
[examples/github-actions.yml](examples/github-actions.yml) loads a service in
CI and compares each pull request with the last run on main.

## The panel

`loadline serve` reads the plans in `./plans`, keeps finished runs in
`./loadline-runs` and serves the panel on `127.0.0.1:8749`. `-demo` starts
the pretend shop instead, with five plans aimed at it and ten days of
invented history, in which a release four days ago halved the shop's
capacity.

| Page | |
|---|---|
| Live | The run in progress, second by second: latency above, answers and failures below, the plan's level dashed. Or, when nothing is running, the plans to start. |
| Runs | Every run kept, with its p95 over time as a line |
| Run | The figures, the same chart for the whole run, latency by percentile and as a distribution, the thresholds, statuses and errors, each request, and the run before it |
| Plans | Each plan's shape over time, its mix and its thresholds |
| Compare | Two runs side by side |

| | |
|---|---|
| ![Live](docs/screenshots/live.png) | ![Runs](docs/screenshots/runs.png) |
| ![Plans](docs/screenshots/plans.png) | ![Compare](docs/screenshots/compare.png) |

It follows the system's light or dark setting.

## Command line

```
loadline run [flags] plan.json
loadline run -url URL [-method GET] [-rate N | -users N] [-duration 30s] [-ramp 0s] [flags]
  -allow host,10.0.0.0/8      hosts besides loopback that may be loaded
  -format text|markdown|json  report format
  -out file                   also write the full result as JSON
  -save dir                   also keep the result in a runs directory
  -quiet                      no progress line
  -insecure                   accept any certificate from the target
  -seed N                     repeatable mix and template values
loadline check [-allow ...] plan.json...
loadline compare [-tolerance 0.1] [-format ...] before.json after.json
loadline serve [flags]
  -addr 127.0.0.1:8749        panel
  -plans plans                plan files, reread whenever the panel asks
  -data loadline-runs         finished runs ("" keeps them in memory)
  -allow ...                  as for run
  -token / $LOADLINE_TOKEN    require a token for the API
  -listen-any                 allow a panel address outside loopback (then a token is needed)
  -read-only                  show runs, start nothing
  -demo                       the pretend shop, its plans and invented history
loadline target [-addr 127.0.0.1:8750] [-capacity 16] [-speed 1]
```

## How it measures

- Latency, service time and time to first byte for every request, in
  log-linear histograms accurate to about 1.5%, per second, per request and
  for the whole run.
- Connection reuse, bytes received, statuses, and failures sorted into
  timeouts, refused and reset connections, early closes, DNS, TLS and
  blocked targets.
- Answers count in the second they arrive. A run stopped early keeps what
  it measured and is marked stopped.

More in [docs/architecture.md](docs/architecture.md).

## Running it in a container

```sh
docker compose -f deploy/docker-compose.yml up --build
```

The image runs the demo, with the panel published on the host's loopback
only; its load stays inside the container.

## Security

See [SECURITY.md](SECURITY.md). In short: loadline sends load only to
loopback unless a host is named with `-allow`, checks again after name
resolution and on every redirect, caps rates and durations, and keeps the
panel on loopback behind an action header, with a token when it is not.

## License

[MIT](LICENSE)
