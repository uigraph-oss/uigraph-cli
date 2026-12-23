# UIGraph CLI

`uigraph-cli` syncs service metadata and API specifications from your repository to UiGraph.

It is designed for CI/CD workflows and works with a repository-level `.uigraph.yaml` file.

## Documentation

Full setup, configuration, and usage guides live in the official UiGraph docs:

- [UIGraph Documentation](https://docs.uigraph.app/)
- [UIGraph CLI Docs](https://docs.uigraph.app/uigraph-cli)

This README stays intentionally brief. The hosted docs are the source of truth for configuration, supported inputs, and end-to-end workflows.

## Installation

### Install with Go

```bash
go install github.com/uigraph-oss/uigraph-cli@latest
```

### Run with Docker

No Go install required. Pull the published image from Docker Hub and sync from your repository:

```bash
docker pull uigraph-oss/uigraph-cli:latest

docker run --rm \
  -e UIGRAPH_TOKEN \
  -v "$(pwd):/workspace" \
  -w /workspace \
  uigraph/uigraph-cli:latest sync
```

Mount your repo at `/workspace` so the CLI can read `.uigraph.yaml` and API specs. Pass any sync flags after the image name (for example `sync --dry-run`).

### Build from source

```bash
git clone https://github.com/uigraph-oss/uigraph-cli.git
cd uigraph-cli
make build
```

## Quick Start

1. Add a `.uigraph.yaml` file to your repository.
2. Set `UIGRAPH_TOKEN` in your CI environment.
3. Run:

```bash
uigraph-cli sync --enterprise
```

`--enterprise` points the CLI at the UiGraph gateway (`--enterprise=DEV` for the dev
environment), so there is no need to set
`UIGRAPH_GATEWAY_URL`. Self-hosted instances keep using `--api-url` or `UIGRAPH_GATEWAY_URL`.

Example:

```yaml
version: 1

service:
  name: Booking Service
  category: Backend
  description: Handles booking lifecycle and availability
  repository:
    provider: github
    url: https://github.com/company/booking-service

apis:
  - name: booking-service-openapi
    type: openapi
    path: ./openapi.yaml
```

### Videos

A video is one YAML file, or two when its scenes are drawn by hand: its story, and a design file that
says how each scene is drawn, named by the scene's `id`.

```yaml
videos:
  - .uigraph/videos/how-sso-works.yaml
  - path: .uigraph/videos/transfers/video.yaml
    designPath: .uigraph/videos/transfers/design.yaml
```

A video whose files haven't changed since the last sync is skipped, so edits made to it in UIGraph stay.
When they have changed, the repository's version wins, and the edits are kept in the video's history.

## Common Usage

```bash
uigraph-cli sync
uigraph-cli sync --config ./config/.uigraph.yaml
uigraph-cli sync --dry-run
uigraph-cli sync --enterprise
uigraph-cli sync --enterprise=DEV --dry-run
```

Record a release from a tag-triggered pipeline job. The version, notes and
commit range are resolved from git at the moment the tag is cut:

```bash
uigraph-cli release
uigraph-cli release --version v1.2.3 --notes-file ./RELEASE_NOTES.md
uigraph-cli release --dry-run
```

Record the test results of a CI job on the service's Tests tab. It reads JUnit XML, which
most test tools can write, and can attach one report file (Markdown, PDF or HTML):

```bash
uigraph-cli test-report push --junit 'results/*.xml' --pack E2E --environment staging
uigraph-cli test-report push --junit 'results/**/*.xml' --report report.html --pack E2E --environment staging
uigraph-cli test-report push --junit 'results/*.xml' --pack E2E --environment staging --dry-run
```

Run it after the tests, also when they failed. The commit, branch and link to the job are
read from GitHub Actions or GitLab CI. Pushing the same results again from the same job
replaces the run; a re-run of the job, or another job of a matrix, gets a run of its own.
If matrix jobs can write identical files, tell them apart with `--external-id`.
See [examples/ci-cd/github-actions-tests.yml](examples/ci-cd/github-actions-tests.yml).

> Failure messages and test output are sent as they are. Anyone who can open the service
> can read them, so keep secrets out of what your tests print.

## What It Supports

- Syncing service metadata to UIGraph
- Syncing API specs such as OpenAPI, GraphQL, and gRPC
- Syncing cost category tags that decide which cloud resources roll up into a service's costs, and which tags name the environment they are in
- Syncing test packs and test cases, including reference screenshots
- Syncing walkthrough videos, including the local images they show (`image: ./screens/quote.png`, `thumbnail: ./cover.png`), in a style from your Catalog by name or slug (`video: { style: acme-print }`)
- Scanning the repo for timeline events — ADRs, postmortems, and CHANGELOG releases
- Recording a release on the timeline from a CI/CD tag job via `uigraph-cli release`
- Recording a CI job's test results and report via `uigraph-cli test-report push`
- Running cleanly in CI/CD pipelines
- Capturing git metadata during sync

## Development

```bash
make build
make test
```

## License

MIT. See [`LICENSE`](LICENSE).
