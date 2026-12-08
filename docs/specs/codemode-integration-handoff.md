# Handoff: integrate ai-sdk v0.10.0's `codemode` module into tau

Written 2026-12-08 at the end of the session that moved the sandbox out of tau. Read this whole file before touching
anything: it contains the exact requirements, the behaviour changes that will surprise you, and four traps this session
already hit.

## Objective

tau's `codemode` tool keeps behaving exactly as it does today, but its sandbox comes from
`github.com/samcharles93/ai-sdk/codemode` (v0.10.0) instead of the local `internal/codemode` package. Then delete the
local package.

This is an import and wiring change, not a rewrite. The sandbox code is the same code, moved, with six bug fixes and a
new engine.

## Definition of done

1. `internal/codemode/` is deleted, and nothing imports it.
2. tau builds, vets, lints and tests green with the ai-sdk module.
3. `go mod tidy` leaves tau with no direct `github.com/dop251/goja` requirement.
4. The codemode tool's description, config keys, tool result shape, progress lines and tui2 rendering are unchanged, apart
   from the behaviour changes listed in "Model-visible changes".
5. Docs and `AGENTS.md` describe the new arrangement, and the "no memory limit" claim is gone.
6. A smoke test proves a script still runs end to end in the built binary (see "Verification", which also tells you what
   you are not allowed to do).

## Step 0: prerequisite, and it will block you

**The nested module has no version tag.** `ai-sdk` tags the root module as `v0.10.0` (pushed, annotated, points at
`efc6fd8`), but a nested module needs its own tag. `go get github.com/samcharles93/ai-sdk/codemode@v0.10.0` will fail
with "no matching versions" until `codemode/v0.10.0` exists on the same commit and is pushed:

```sh
cd /work/projects/ai-sdk
git tag -a codemode/v0.10.0 -m "codemode: v0.10.0" efc6fd8
git push origin codemode/v0.10.0        # both remotes: gitea and origin
```

If you cannot tag (no push access, or the maintainer wants a different version number), the fallback is a pseudo-version:
`go get github.com/samcharles93/ai-sdk/codemode@efc6fd8`. Say which you did in the PR. Do not use a `replace` directive
to a local path: CI has no local checkout, and it hides the missing tag.

## Step 1: the import swap

`internal/agent/tools/codemode.go` is the **only** file that imports the package:

```
internal/agent/tools/codemode.go:13:  "github.com/samcharles93/tau/internal/codemode"
```

Change that one import to `github.com/samcharles93/ai-sdk/codemode`. Everything else in the file compiles unchanged,
because the API is the same. Verified symbol by symbol:

| tau uses | ai-sdk v0.10.0 | Notes |
| --- | --- | --- |
| `codemode.New(tools, cfg)` | same | default engine is now quickjs-wasi |
| `codemode.Config{...}` | same fields plus new ones | see the config table below |
| `codemode.ToolSpec{Name, Description, InputSchema, OutputSchema, Execute}` | same | |
| `(*Sandbox).SetTools` | same | rebuilt per call, as today |
| `codemode.ExecOptions{Store, MaxOutputTokens, OnCall}` | same | |
| `codemode.Result`, `.OK`, `.Value`, `.Output`, `.Calls`, `.Error`, `.Duration`, `.StoreWrites` | same | |
| `Result.Format(tokens) (string, bool)` | same | now rune-safe when truncating |
| `Result.Render()` | same | used for the temp-file spill |
| `codemode.StoreWrites{Set, Delete}` | same | |
| `codemode.Call{Name, Status, Duration, Error}` | same | |
| `codemode.RenderDeclarations(tools, budget) (string, int)` | same signature | behaviour differs, see below |
| `codemode.ToolSpec` in `codemodeDeclaredTools`/`codemodeCallableTools`/`codemodeSpec` | same | |
| `codemodeProgress(ui) func(codemode.Call)` | same | progress lines unchanged |

New in ai-sdk that tau should consider, but must not block on: `NewWithEngine`, `GojaEngine` (fallback for comparisons),
`Sandbox.Stats()` (live and leaked worker counts), `Config.MemoryBytes`, `Config.AdmissionWait`, `Config.JoinGrace`,
`ErrNoCapacity`, `SearchToolsIn` (namespace-scoped search), `RenderDeclarationsReport`.

## Step 2: delete the local package

Remove `internal/codemode/` entirely, including all four test files. Do **not** port its tests: they now live in
`ai-sdk/codemode` (the same 32 tests, plus new ones for the six fixes, plus engine-parity and benchmarks). Porting them
back would give two copies to maintain.

## Step 3: config and wiring requirements

`internal/agent/tools/codemode.go`, `func RegisterCodemodeTool` and `newCodemodeTool`:

1. Map `tools.CodemodeConfig` onto `codemode.Config`. Today it sets `Timeout`, `MaxCalls`, `MaxConcurrency`. Add:
   - `MemoryBytes` — new sandbox bound, default 64 MiB. Expose it from tau config as `codemode.memory_bytes` (requirement
     7) or leave the default; if you leave it, still pass it explicitly so the number is visible at the call site.
   - `AdmissionWait` — default 60 s. Pass it explicitly and decide what a queued script waiting 60 s means for a turn
     (see "Behaviour changes", item 3).
2. Handle `codemode.ErrNoCapacity`. `Sandbox.Execute` can now return it when no worker slot frees up within
   `AdmissionWait`. Today the code folds every `Execute` error into an in-band `invalid_params` result, which would be
   wrong: "no capacity" is not the model's fault and must not be reported as bad parameters. Map it to
   `IsError: true, ErrorKind: "codemode_no_capacity"` with a message saying another script is still running.
3. Keep the existing error mapping for source errors (`invalid_params`) and script failures (`codemode_<kind>`).
4. `internal/app/chat.go`: no signature changes. `registerCodemodeTool` and `codemodeSettings` stay as they are.
5. `internal/agent/coordinator_codemode.go`: no changes. `NestedCallPolicy`, the deny list and the plugin
   `before_tool_exec` hook are host policy and deliberately do not move.
6. `internal/tui2/codemode.go` and `internal/agent/tools/codemode.go`'s `CodemodeDetails` / `CodemodeCall` types:
   unchanged. `tools.CodemodeDetails` is tau's own type built from `codemode.Result`; keep it that way rather than
   exposing the sandbox's types to the TUI.

## Step 4: model-visible behaviour changes (document all of these)

These are the six fixes landing in tau's behaviour once it uses v0.10.0. Each one needs a docs line and, where noted, a
test in tau.

1. **Memory is now bounded at 64 MiB per script (was: unbounded).** A script that legitimately allocates more now fails
   with `InternalError: out of memory`, which the script can catch. Update the limits table
   (`docs/codemode.md:113`, currently "**No limit.**") and drop the "bounded by the deadline alone" wording. Add the
   failure mode to the failure-mode table.
2. **An `// @options:` line on any line but the first is now an error** naming the line, raised before the VM starts.
   Previously it was silently ignored and the script ran with the default budget. This will break a model that writes a
   blank line first, so the tool description in `internal/agent/tools/codemode.go` (the `code` parameter's description)
   must say "first line" explicitly, and `docs/codemode.md`'s options section must say that anywhere else is an error.
3. **A script queues for a worker instead of blocking indefinitely.** `AdmissionWait` (60 s default) then
   `ErrNoCapacity`. Worth documenting under limits, and worth checking: a queued script holds the turn, so a fast
   `ErrNoCapacity` may be better than a 60 s wait if tau runs with `parallelToolCalls`.
4. **`searchTools` ranks by words matched, not substring count, and handles CJK and canonical equivalence.** No tau code
   changes, but `docs/codemode.md`'s globals table is fine and the ranking description in the tool description (if any)
   should not contradict it.
5. **One huge declaration is summarised rather than crowding out everything else.** Descriptions can now contain a
   `describeTool("...")` pointer line. No code change; if tau's docs quote a rendered declaration example, check it.
6. **Truncation is rune-safe.** Fixes the codemode output path only. tau's own compaction clamp is still broken and is
   tracked separately: see "Do not do" and issue #277.

## Step 5: config keys to add

`internal/config/codemode.go` (`CodemodeConfig`), following the existing pattern (`WithDefaults`, `codemodeWarnings`,
camelCase aliases, `config_parity_test.go` fixture, `docs/config-example.yaml`, `docs/configuration.md`):

| Key | Type | Default | Why |
| --- | --- | --- | --- |
| `memory_bytes` | int64 | 67108864 | The new hard bound; a user on a big script may need more |
| `max_scripts` | int | 2 | Was never configurable; the sandbox now has real admission accounting (#280) |
| `admission_wait` | duration | 60s | How long a script queues before failing |

Also required, from #280: `max_tool_input_bytes` and `max_tool_output_bytes` are **not** implemented upstream yet, so do
not invent them here. File nothing that pretends they exist.

Environment variables: the sandbox reads `AI_SDK_CODEMODE_MAX_WORKERS` for the worker cap. tau already owns
`TAU_CODEMODE` (enable/disable). Decide and document one of:
- tau maps `TAU_CODEMODE_MAX_WORKERS` onto `Config.Executions` and ignores the ai-sdk variable (recommended: one
  namespace, and `TAU_` is what tau's other knobs use), or
- tau documents both and lets the ai-sdk one win when set.

Pick one, write it in `docs/codemode.md` and in the config warnings, and add a test for whichever precedence you chose.

## Step 6: dependency and build requirements

1. `go get github.com/samcharles93/ai-sdk@v0.10.0 github.com/samcharles93/ai-sdk/codemode@v0.10.0`
   (`tau` currently requires root `ai-sdk v0.9.0`; bump it in the same commit).
2. `go mod tidy`, then confirm `github.com/dop251/goja` is gone from tau's `go.mod`. It is only there because of
   `internal/codemode`; ai-sdk's codemode module carries it in its own `go.mod` for `GojaEngine`.
3. `go build ./...` and check the binary size delta. The vendored wasm is 637 KB and goja's code leaves, so the net change
   may be small or negative. Record the before/after in the PR.
4. The wasm module compiles once per process, lazily, on the first codemode execution, at a cost of roughly 200 to 260 ms.
   Nothing to build, but do not add startup work for it: do not eagerly warm it.
5. `go.work`: tau's workspace does **not** include `/work/projects/ai-sdk` (despite what the ai-sdk-workflow skill says).
   tau builds against the pinned module version, so the tag in step 0 is what CI will resolve.

## Step 7: tests

Delete: `internal/codemode/*_test.go` (30 tests, now upstream).

Keep passing, unchanged: `internal/agent/tools/codemode_test.go`, `internal/agent/tools/codemode_progress_test.go`,
`internal/agent/coordinator_codemode_test.go`, `internal/agent/coordinator_codemode_exposure_test.go`,
`internal/tui2/codemode_test.go`, `internal/tui2/codemode_render_test.go`, `internal/tui2/codemode_progress_test.go`.

Add:
1. A test that `ErrNoCapacity` maps to `codemode_no_capacity` and **not** `invalid_params`. Use a sandbox config with
   `Executions: 1` and `AdmissionWait` near zero, and hold the slot with a script that sleeps in a tool.
2. A test that `memory_bytes` reaches the sandbox: a script allocating past the configured cap yields
   `codemode_<kind>` with the out-of-memory text, and the process survives.
3. A test that an options line on line 2 comes back as `invalid_params` with a message naming the line, since that
   behaviour changed.
4. A test for the env-var precedence you chose in step 5.

## Step 8: documentation

Required edits, all in this change, not a follow-up:

- `docs/codemode.md`: limits table (memory row, in-flight calls row now "two scripts at once, `max_scripts`"), the
  `// @options` section (error off the first line), a new failure-mode row for out-of-memory and for no-capacity, and a
  line saying the sandbox is provided by the ai-sdk `codemode` module.
- `docs/configuration.md` and `docs/config-example.yaml`: the three new keys.
- `docs/tools.md:79-81`: replace "It runs scripts in `internal/codemode`, a leaf package with no tau imports" with the
  ai-sdk module path.
- `AGENTS.md`:
  - line 144 architecture tree: `internal/codemode/` is gone, note that the sandbox comes from ai-sdk.
  - lines 450-453 "Where to Look": rewrite the codemode tool entry to say the sandbox is
    `github.com/samcharles93/ai-sdk/codemode` (quickjs-wasi under wazero), and that `NestedCallPolicy` stays in tau.
  - line 588 config entry: add the new keys.
  - The "Project Organisation" package list: remove or rewrite the `internal/codemode` bullet.
- Grep for stale claims before you finish: `grep -rn "internal/codemode" . --include=*.md --include=*.go` must return only
  this handoff file.

## Step 9: verification, and the one thing you must not do

1. `gofumpt -w .`, `go fix ./...`, `go vet ./...`, `golangci-lint run ./...`, `go test -race ./...` (tau's `task check`
   runs exactly these).
2. **Never call Sam's models or inference endpoints without explicit permission.** That includes llama-swap on
   `10.36.25.188:5800`, any `/v1/models` probe, Ollama, and hosted provider APIs. A previous session hammered that host
   and broke someone else's workload. It is recorded in the memory vault; do not repeat it.
3. So verify the integration without a model: unit tests plus a headless run against a fake or local stub you start
   yourself. If you want a real end-to-end TUI check, ask first, and say which provider and model you intend to use.
4. If you do get a real run, the check is: enable codemode, ask for a script that reads three files through one
   `Promise.all`, and confirm one `codemode` tool call with three nested `read` calls, the collapsed row showing
   `N calls`, and live progress lines ticking while it runs.

## Traps this session already hit (do not rediscover)

1. **Native tool-call JSON in a heredoc or shell string mangles escaping.** The `// @options` JSON, and `\"` inside Go
   raw strings, both got corrupted by nested quoting. Write test fixtures with the `write` tool, not `bash -c`.
2. **Concurrent edits to `codemode.go` failed twice** because two edits touched overlapping regions of the same file.
   Batch changes to one file into one edit call.
3. **A pre-existing lint failure exists on `main`:** `internal/agent/coordinator_skills.go` `handleRunSkill` is 82 lines
   against an 80-line `funlen` limit. Verified by linting a pristine `main` worktree. Do not "fix" it as part of this
   change; note it if CI fails for it.
4. **`go test ./...` is not enough** to prove a TUI change. tui2's codemode rendering is driven by
   `ChatToolExecutionCompletedEvent.Details`, which only a real event path produces.

## Out of scope, deliberately

Do not fold any of these into this change. They are separate issues with their own context:

- #277 compaction clamp is not rune-safe (tau's own code, unaffected by the swap).
- #278 `reachesTools`: wait for late-registering plugin tools.
- #279 plugin namespaces and `describeNamespace`.
- #280 the config knobs listed in step 5 are in scope; the tool-io byte caps in the same issue are not, because upstream
  does not implement them.
- #262 persist `store`/`load` in the session.
- #265 `models.classify`, #266 `models.generateImages`: both get much easier once this lands, because in ai-sdk they can
  call `runtime.Decide` and `runtime.ImageProvider` directly instead of through a bridge interface. That rework belongs
  to those issues, not this one.

## Process requirements

1. Conventional commits (`feat:`, `fix:`, `chore(deps):`). The dependency bump is its own `chore(deps):` commit, separate
   from the wiring.
2. Open a PR. Do not push implementation commits straight to `main`; an earlier session did and it was called out. Merge
   once CI is green.
3. Release-please owns versioning in tau. Do not hand-edit versions or tags.
4. If you find something wrong in ai-sdk's codemode, file it there with the reproduction; do not patch around it in tau.
