# Development

`mise run install` sets up the commit hook. `mise run test` searches for secrets first.

From 0.8.0 on a database migration must not break the version before it: both run during an
upgrade.

A new migration `NNNN_name.sql` comes with its undo step `NNNN_name.down.sql` in the same folder;
the queue tests fail without it. They also fail when undoing all new migrations does not give back
the columns, constraints and indexes of before, and they migrate up again afterwards. Each new
migration adds its own rows to `TestUndoAndUpAgain`, which checks that rows survive. See
[operations](operations.md#undo-a-database-migration).

The release candidate `vX.Y.Z-rc.N` and the final `vX.Y.Z` are tags on the same commit of `main`,
so the lines that name the version go into the pull request that brings the change. The release
candidate is what gets tested; the final version gets only `test/cluster/run.sh`.

The tests need Linux, Docker, `helm` and the envtest binaries:

    mise run test

The slow and the end-to-end tests are in `*_nightly_test.go` files (build tag `nightly`) and run
only with:

    mise run test:nightly

Without Linux, the parts that need neither Docker nor envtest run in a container:

    docker run --rm -v "$PWD":/src -w /src golang:1.27.5-bookworm go test ./internal/session/ ./internal/wrapper/

Image:

    mise run image

Terminal pictures for the docs, with their text, in `dist/pictures`: a kind cluster of their own
with invented objects and the stand-in for Claude Code. `ANY_DOCS_DENYLIST` may name a file of
words that must not be pictured. CI uploads them as the artifact `terminal-pictures`:

    CLUSTER_KUBECONFIG=$PWD/pictures.kubeconfig mise run docs:pictures

To refresh the pictures of the docs, download the artifact `terminal-pictures` of a CI run on
`main`, copy its `.svg` files to `docs/images` and the text of each `.txt` into the code block
under its picture. Never edit a picture by hand. `scripts/check-pictures.sh` (part of
`mise run secrets`) fails on an image under `docs` that the task does not write, is missing or is
on no page.

Cluster test against an installed operator, asks no model (parameters at the top of the script;
`serviceNamespaces` must list the namespace, a closed API must admit its `history-reader` pods):

    NAMESPACE=sessions test/cluster/run.sh

The cluster cases CI runs for a pull request, in a kind cluster of their own; needs `aws` too, for
the case `backup`, which runs the commands of [the backup guide](backup.md):

    CLUSTER_KUBECONFIG=$PWD/ci.kubeconfig mise run ci:kind

One webhook event per second for a time (default 600 s) with one open event stream, to run beside
an upgrade or a lost copy; it needs `webhook.enabled`:

    NAMESPACE=sessions test/cluster/steady.sh 600

The nightly makes a kind cluster of its own, upgrades the last release to the tree under traffic,
runs the cluster cases in phases and the Go tests with the tag `nightly`, and ends non-zero when a
check failed or was skipped. It needs Docker, `kind`, `kubectl`, `helm`, `jq` and `openssl`, and
takes close to two hours (phases and parameters at the top of `test/nightly/run.sh`):

    CLUSTER_KUBECONFIG=$PWD/nightly.kubeconfig mise run nightly:all

One phase alone: `nightly:functions`, `nightly:load`, `nightly:failures` or `nightly:gvisor`.

The [nightly workflow](https://github.com/szymonrychu/any-agents-session-operator/actions/workflows/nightly.yml)
runs every phase of `main` each night on GitHub's runners, one job and one kind cluster for each,
and anyone can read its results. It leaves out:

- the checks started by hand (below): they need tokens of a real model, or a cluster, storage
  class or repositories of your own;
- running the phases together: `evict` never runs beside `gv-long`, and no phase sees what an
  earlier one left in the cluster;
- `NIGHTLY_POD=1`, the run inside a privileged pod of a cluster;
- arm64: the jobs run on amd64 only.

Checks started by hand only, never by CI: `demand:claude` uses the real Claude Code and costs
tokens; `demand:storage`, `demand:git` and `demand:load` use the stand-in. Each prints what it needs
(checks and parameters at the top of `test/demand/run.sh`):

    KUBECONFIG=cluster.yaml mise run demand:claude turn-subscription
