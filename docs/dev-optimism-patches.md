# Iterating on the optimism fork

This repo depends on a patched fork of `ethereum-optimism/optimism` for the
RSK adapter (op-service hooks, op-node L1 head polling, RSK contract
patches, etc.). The fork lives at **`github.com/jurajpiar/optimism`** and is
pulled into rollup builds via a pinned pseudo-version in `go.mod`:

```
replace github.com/ethereum-optimism/optimism => github.com/jurajpiar/optimism v1.17.1-0.<ts>-<sha>
```

Production builds resolve the dependency through the Go module proxy — no
`../optimism` clone required. Operators get a single-repo workflow:
`git clone rollup && go build ./cmd/...`.

## When you need to change optimism code

The dependency-graph entries that come from optimism (anything imported as
`github.com/ethereum-optimism/optimism/...`) live in the fork. Edits to
those packages — e.g. extending op-service hooks, changing op-node wiring,
updating contract patches — must happen in the fork, not in this repo.

The flow has three phases: **set up local override**, **edit + commit**,
**publish + repin**.

### 1. Set up the local-dev workspace override

Clone the fork as a sibling of this repo (only once):

```sh
git clone git@github.com:jurajpiar/optimism.git ../optimism
```

Switch `go.work` from production to local-dev mode by uncommenting the
`use (...)` block at the bottom of the file:

```go
go 1.25.5

// production / fresh-clone shape
// use .

use (
	.
	../optimism
)
```

This makes `go build` in rollup resolve optimism imports against your local
clone instead of the proxy-pinned version. Any change you make in
`../optimism/op-node/...`, `../optimism/op-service/...` etc. is picked up
on the next build with no further steps.

### 2. Edit, build, commit in the fork

Iterate as normal:

```sh
cd ../optimism
# edit files
cd ../rollup && go build ./...                # fast feedback loop
cd ../optimism
git checkout -b feat/my-change pre-mvp_refactor
git commit -am "feat(op-service): describe the change"
```

When you're ready to share the change, push the branch (or merge into
`pre-mvp_refactor` and push that):

```sh
git push origin pre-mvp_refactor
```

> **Pre-mvp_refactor as the patch series.** All RSK adapter patches stack on
> the `pre-mvp_refactor` branch in `jurajpiar/optimism`. Use it as the base
> for new patches; merge feature branches back into it when ready. Do not
> push to a published `develop` — that branch tracks upstream Optimism for
> rebases.

### 3. Repin and clean up

Once your fork commit is on the remote, update this repo's pin so fresh
clones (and CI) pick it up:

```sh
cd ../rollup
NEW_SHA=$(cd ../optimism && git rev-parse HEAD)
go mod edit -replace "github.com/ethereum-optimism/optimism=github.com/jurajpiar/optimism@$NEW_SHA"
go mod tidy
go build ./...
```

`go mod tidy` resolves the SHA into a `vX.Y.Z-<ts>-<sha12>` pseudo-version
by fetching the commit metadata from the proxy. The replace line in
`go.mod` should now show the new pseudo-version.

Switch `go.work` back to the production shape:

```go
go 1.25.5

use .

// (local-dev override block stays commented for next time)
```

Verify a fresh-clone-style build still works:

```sh
go build ./...                                 # should resolve via proxy
```

Commit the pin bump and the workspace cleanup together:

```sh
git add go.mod go.work
git commit -m "go: bump optimism pin to <sha12>; revert ../optimism workspace use"
git push
```

## Common mistakes

- **Forgetting to push the optimism commit before bumping the pin.**
  `go mod tidy` will fail with "unknown revision" because the proxy can't
  fetch a commit that isn't on the remote. Push first, repin second.

- **Force-pushing the optimism branch after pinning a SHA.** If you
  amend or rebase a commit that this repo's `go.mod` already references,
  the orphaned SHA may stay reachable on GitHub for a while but will
  eventually be garbage-collected, breaking fresh clones. If you must
  rewrite history, repin to the new SHA in the same change.

- **Leaving the `../optimism` workspace use enabled when committing.**
  Production builds (CI, `go install`) need to resolve everything via the
  proxy. The local-dev override is per-checkout state. Always revert
  `go.work` to `use .` before pushing.

- **Editing optimism imports inside the rollup repo.** Anything under
  `github.com/ethereum-optimism/optimism/...` lives in the fork; if you
  change those files inside `../optimism`, only the fork is updated. The
  rollup repo itself only contains `github.com/jurajpiar/rollup/...`
  packages and the binary cmd entry points.

## What lives where

| Concern | Where it lives | Why |
|---|---|---|
| RSK adapter glue (l1source, trie, txmgr, nodecfg, oprsktoml, challenger) | `rollup/rsk/` | Pure additions; never overlap with upstream paths, so no rebase friction |
| Production cmd binaries (`oprsk-{sequencer,batcher,proposer,challenger}`) | `rollup/cmd/` | Consumed by GitHub release CI, deployed to operators |
| One-off tooling (`bridge-test`, `drain-roles`, `deploy-rollup`) | `rollup/cmd/` | Same; depends on rollup-side helpers |
| RSK-specific contracts | `optimism/packages/contracts-bedrock/` | Co-located with upstream contracts so three-way merges handle most upstream contract churn during rebases |
| op-service / op-node / op-batcher / op-proposer code | `optimism/` | Patches must extend or override types defined inside upstream packages — can't be done from outside the package |
| Pseudo-version pin | `rollup/go.mod` `replace` directive | Single source of truth for which fork commit production builds use |
| Workspace override | `rollup/go.work` (commented unless iterating) | Per-checkout developer convenience, not a build dependency |

## TL;DR cheatsheet

```sh
# enable local override (once per dev machine)
git clone git@github.com:jurajpiar/optimism.git ../optimism
# then uncomment the `use (...)` block in go.work

# iterate
cd ../optimism && edit ... && commit && push
cd ../rollup
go mod edit -replace "github.com/ethereum-optimism/optimism=github.com/jurajpiar/optimism@$(cd ../optimism && git rev-parse HEAD)"
go mod tidy
# revert go.work to `use .`
git add go.mod go.work && git commit -m "go: bump optimism pin"
git push
```
