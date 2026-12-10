# testease

Run scenarios against machines and save what happened.

Test results and the conclusion drawn from them are separate. You can inspect
or rejudge a saved run without running it again.

## Download

Each [release](https://github.com/jmurray2011/testease/releases) has an
archive for Linux (`linux-amd64.tar.gz`) and Windows (`windows-amd64.zip`),
and a `SHA256SUMS` to check them against. Each archive holds `testease` and
the desktop app, `testease-desktop`, side by side: the app starts runs with
the `testease` beside it. Unpack it anywhere and put the folder on `PATH`.
The Linux app needs the system's OpenGL and X11 or Wayland libraries, which a
desktop install already has. The Windows build is not signed, so SmartScreen
asks before it first runs.

## Two minutes, from a clone

You need a Docker daemon and Go. Nothing else.

From a checkout, `make build` writes `./testease`. To put it on `PATH`, use
`make install` with `GOBIN` set to a directory already on `PATH`.

    make build
    ./testease doctor hello --scenario-root examples --strict

`doctor` checks what a run needs before the run. On a new machine it will
tell you the image is missing and print the command that fixes it:

`--strict` also makes warnings fail the check, which is useful in CI. Without it,
`doctor` reports warnings but allows a run to proceed.

    fail  images  not on the configured daemon(s) - debian:12-slim
                  try: docker pull debian:12-slim

Do that, then measure something:

    ./testease run hello --scenario-root examples

    hello-20260822T013007Z
    1 of 1 steps measured; record at scenario-runs/hello-20260822T013007Z
    this record declares expect@3 and running does not judge: testease judge scenario-runs/hello-20260822T013007Z

**Running is not judging.** The run measured; it did not produce a verdict. Run:

    ./testease judge scenario-runs/hello-20260822T013007Z

    expect@3   pass
      met      ask the box what it is

And read what was actually recorded:

    testease render --view tsv   scenario-runs/hello-...    # a row per step
    testease render --view facts scenario-runs/hello-...    # what the probes read

    fact        hello-20260822T013007Z
    os.arch     x86_64
    os.id       debian
    os.kernel   linux
    os.version  12

Now break it. Edit `examples/hello/probes/whoami.sh` to exit 1, run it again,
and judge it: the verdict becomes `regressed` and names the step and the
reading.

## Where the real scenarios are

`examples/hello` is only an example. It shows the scenario file format and the
run/judge/render commands. Put product-specific scenarios in a separate
repository and point at them once:

    export TESTEASE_SCENARIO_ROOT=/path/to/scenarios
    export TESTEASE_RUNS_DIR=/path/to/scenario-runs

Testease runs scenarios and writes records. Your CI system can handle machine
allocation, scheduling, and publishing. The same commands work from a terminal
or from a job.

To run several independent scenarios at once, list them in a batch file and
use `testease batch run batch.yaml`. The batch's `parallel` setting limits how
many scenarios run together; each keeps its own run record. See
[Independent scenario batches](docs/operations.md#independent-scenario-batches).

## What is in a record

A record is a directory. `events.jsonl` holds the results: one JSON object per
line, only ever appended to. Everything else is built from it and can be
deleted and rebuilt:

    events.jsonl     the record itself
    run.json         a cache of it, rebuildable with `render --view meta`
    steps/           each step's stdout and stderr
    artifacts/       files a step declared it wanted kept
    verdicts/        what a judge concluded, written once per judge@version
    cells/           for a census, one record per cell, same shape

A damaged line is never changed on disk. When a record has one, the reader
works around it and reports what it skipped or repaired, and every view shows
that report.

## The rest of the manual

- [Writing scenarios](docs/authoring.md) - the authoring loop, step and host
  templates, sparse matrices, and the probe contract.
- [Running against real machines](docs/operations.md) - target catalogs,
  campaigns, already-running SSH/WinRM/SSM hosts, large media, carry steps,
  secret handoffs, and endpoint targets.
- [Judging and reproducibility](docs/judging.md) - census judges, re-judging a
  saved record, and comparing stable facts across independent runs.
- [Commands](docs/commands.md) - the full command list, exit codes, and the
  external judge contract.
- [Configuration](docs/configuration.md) - every `TESTEASE_*` variable, and
  which values must stay on the command line so the record can show them.

## Building

`make validate` runs the checks: format, vet, lint, tests under `-race`, and
`govulncheck`. It must pass before a change is merged. The first validation run downloads the pinned formatter, linter, and
vulnerability scanner into the ignored `.tools/` directory; they do not need to
be installed globally. The Go version comes from `go.mod`, so the Go toolchain
may be downloaded automatically by Go. `make build` produces the static trimmed
binary. To install it as `testease`, set `GOBIN` to a directory already on your
PATH before running `make install`.

The desktop app, `testease-desktop`, shows what is in the runs directory:
records, their steps and output, batches, campaigns and verdicts. It can also
start everything the CLI does: doctor, run, judge, batch and campaign runs,
render, compare and package, and listing and removing leftover targets in
Docker, EC2 and ECS. It does this by calling `testease`, so a record made from
the app is the same as one made from a terminal.

Other things the app does:

- Compare two or more runs side by side, with the inputs and results that
  differ listed first.
- Show a matrix run as a grid of its cells, coloured by verdict.
- Show a campaign's progress as a board while it runs.
- Start a run from a form built from the scenario's params, with presets and
  "Run again" on any record.
- Ctrl+K jumps to any screen, scenario or run.

The app is a separate Go module under `cmd/testease-desktop` because it needs
cgo, a C compiler and the GL headers (on Debian or Ubuntu, `libgl1-mesa-dev xorg-dev libwayland-dev
libxkbcommon-dev`; on Windows, MinGW-w64 gcc). `make desktop-validate` runs
its checks and `make desktop` builds it. It follows the system's light or dark
mode. It finds the runs directory from `--runs-dir`, then `TESTEASE_RUNS_DIR`,
then the folder last chosen in the app.

The web interface is part of `testease` itself, so it needs nothing beyond
the one static binary:

    testease serve --runs-dir scenario-runs --scenario-root scenarios
    testease web interface on http://127.0.0.1:7357

It shows the same things as the desktop app, worked out by the same code
(`internal/readout`): the runs list with each scenario's recent history, a
record's steps, output, facts and verdicts, a matrix run as a grid, two or
more runs compared, and a running step's output and browser frames live. From
it you can judge a record and check or run a scenario from a form built from
its params. Runs it starts call this `testease`, the same as the desktop app.

Without sign-in it listens on `127.0.0.1` only: a page served there starts
runs with your credentials, so `--addr` refuses any address that is not
loopback, and the server refuses requests whose Host is not a loopback name or
that change something without its own pages' header. Stopping the server with
Ctrl+C stops the runs it started cleanly first; a second Ctrl+C exits at once.

For a team, `--auth auth.yaml` turns on sign-in through your identity provider
(OpenID Connect, by [authkit](https://github.com/jmurray2011/authkit)) and lets
`--addr` listen beyond loopback. Users, role bindings and sessions are kept in
Postgres; the tables are created at startup. Everyone in the org's email
domains who signs in may read; only the people named under `operators` may
judge and start runs. With `--library s3://bucket/prefix`, operators upload
installers, suites and other inputs on an Inputs page and pick them in the run
form by SHA-256. Scenarios can live in S3 too (`--scenario-root s3://...`):
operators create and edit them on the page, each save is checked by loading the
scenario as a run would, and S3 versioning keeps who changed what. See "A
shared web interface" in `docs/operations.md`.

Some tests need real infrastructure and are skipped without it: a Docker daemon
for the provider tests, and `TESTEASE_TEST_WINDOWS_CONTEXT` for the Windows
probe. Skipped tests are reported.

## License

MIT. See `LICENSE`.
