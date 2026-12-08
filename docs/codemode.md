# Codemode

Codemode lets the model write a JavaScript program that calls tau's own tools. The nested calls never enter the
conversation: only the program's output and return value do. That turns a dozen tool round trips into one, and lets a
script filter a large result down to the three lines that matter before the model ever sees it.

It is off by default. See [Enabling](#enabling).

## When it's worth using

- Fan-out: read eight files, grep five patterns, or check a list one item at a time in a single call.
- Filtering: a `shell` command or `grep` whose output is huge and where only a summary matters.
- Chaining: a second call whose arguments depend on the first call's result, without another model turn.

It isn't worth it for one simple call, and a script must never contain anything that needs the user to confirm
mid-way: nested calls are invisible to the user while the script runs.

## Enabling

```yaml
codemode:
  enabled: true
  mode: on
```

`TAU_CODEMODE=1` enables it for one run, which is what a headless `tau -p` invocation usually wants.

## Configuration

```yaml
codemode:
  enabled: false # opt-in; a new tool in every prompt is a behaviour change
  mode: on # "on" | "only"
  timeout: 120s # per-script deadline, including time spent in tools
  max_output_tokens: 10000 # model-facing output budget per call
  inline_budget_tokens: 3000 # tool declarations embedded in the description
  max_tool_calls: 100 # nested calls per script
  max_concurrency: 4 # in-flight nested calls per script
  deny_tools: [codemode, agent] # tools a script may not call
  keep_declared: [] # tools to keep declared in mode "only"
```

| Key | Default | Meaning |
| --- | --- | --- |
| `enabled` | `false` | Registers the tool at all. |
| `mode` | `on` | `on` declares tools normally and lists them in the codemode description. `only` hides every tool except codemode (and `keep_declared`) from the model, so tools are reachable only from a script. |
| `timeout` | `120s` | Hard deadline for one script. Must be at least `5s`; below that no script can call a tool. `// @options {"timeout_ms": ...}` overrides it per call. |
| `max_output_tokens` | `10000` | Budget for the text the model sees. A longer result keeps its start and end and says how much it dropped. |
| `inline_budget_tokens` | `3000` | Budget for the tool declarations in the description. Tools left out stay callable and are found with `searchTools()`. |
| `max_tool_calls` | `100` | Nested calls per script. Past it, calls reject with a message so the script can still return partial work. |
| `max_concurrency` | `4` | Nested calls allowed in flight at once. |
| `deny_tools` | `codemode`, `agent` | Refused from inside a script, before the permission filter runs. Denying `codemode` prevents recursion; denying `agent` stops a whole child agent run hiding behind one call. |
| `keep_declared` | none | In mode `only`, tools that stay declared to the model. |

## The script

The input is the body of an async function, so `await` and `return` both work. An optional first line sets per-call
options:

```js
// @options: {"max_output_tokens": 2000, "timeout_ms": 60000}
const files = ["internal/agent/coordinator.go", "internal/app/chat.go"];
const sizes = await Promise.all(files.map((path) => tools.read({ path })));
text(sizes.map((src, i) => files[i] + ": " + src.split("\n").length + " lines").join("\n"));
```

`max_output_tokens` and `timeout_ms` are the only keys. Anything else, or the line anywhere but first, fails the call
before the script runs.

### Globals

| Global | Behaviour |
| --- | --- |
| `tools.<name>(args)` | Calls a tool and returns a promise. Identifier-invalid characters in a name become `_`, so `tools["mcp__dev-radius__search"]` and `tools.mcp__dev_radius__search` are the same tool. A failed call rejects with an `Error` carrying the tool's error text. |
| `text(value)` | Appends a text item to the output. Non-strings are JSON encoded. |
| `return value` | Appends like `text()`. |
| `console.log/info/warn/error/debug` | Appends a console line, shown in one `<console_output>` block after the output. |
| `exit()` | Ends the script successfully, keeping the output produced so far. |
| `store(key, value)` / `load(key)` | JSON scratch that survives between scripts in one session. `store(key, undefined)` deletes. Caps: 256 KiB per value, 1 MiB total. |
| `ALL_TOOLS` | `{name, description}` for every callable tool. |
| `searchTools(query, {limit})` | Ranks callable tools by relevance, default limit 8. Plugin and MCP tools are not declared in the description, so this is how a script finds them. |
| `describeTool(name)` | A tool's description and its TypeScript declaration. |

### Live progress

While a script runs, each nested call reports one line as it finishes, so the tool row stays alive instead of freezing until the script returns:

```
✓ read (3ms)
✓ read (5ms)
✗ shell (30ms): command not allowed
```

The same lines appear in the expanded tool box afterwards, so what streamed past matches what stays on screen. A call still running when the script ends or is cancelled isn't streamed (the tool call has already returned), but it is listed as `cancelled` in the result.

### The result

The output starts with `Script completed in 1.2s` or `Script failed in 0.3s`, followed by each text item (`==> text 1/2
<==` when there's more than one), then one `<console_output>` block, then `Script error: ...` for a failure. A failed
script keeps whatever output it produced before the failure. Nested calls made before a failure are not undone.

## Limits

| Limit | Value |
| --- | --- |
| Deadline | `codemode.timeout`, or the script's own `timeout_ms`. |
| Nested calls | `codemode.max_tool_calls` per script. |
| In-flight calls | `codemode.max_concurrency` per script; two scripts at once across the process. |
| Output | 16 MiB of text and 100,000 items, whichever runs out first. Past either, the script fails. |
| Model-facing output | `codemode.max_output_tokens`. When a result is shortened, the full text is written to a temp file and its path is appended, so the model can read or grep it instead of re-running the script. |
| Call depth | 2048 JavaScript frames. Deeper recursion throws rather than growing the Go stack. |
| Script size | 256 KiB. |
| Memory | **No limit.** The interpreter has no heap cap, so a script that allocates hard is bounded by the deadline alone. Filter or aggregate instead of accumulating. |

## Keeping it out of the context

Codemode is one of four places tau bounds what reaches the model, and it only works as part of that set:

1. **Tool output truncation.** Every built-in tool clamps its result to 2000 lines or 50KB, whichever is hit
   first, and says so. `shell` and `codemode` additionally write the full text to a temp file named in the result.
2. **Codemode budgets.** The token budget above, the 16 MiB engine cap, and `codemode.inline_budget_tokens` for the
   declarations in the tool description. Plugin and MCP tools stay undeclared so that description doesn't grow with each
   server that connects.
3. **Auto-compaction.** `auto_compact` summarizes history once the request approaches the model's context window
   (`threshold_ratio`) down to `target_ratio`.
4. **Summarisation clamping.** When history is compacted, tool results are clamped to 2000 characters each before the
   summary request. Without that, one large tool result makes the summarizer pay for exactly what it is there to remove.

The practical rule for a script: return the conclusion, not the data. Text the model doesn't need is text you paid for
twice, once in the script's output and again in every later request that carries the conversation.

## The sandbox

A script can reach nothing except the tools it's given. There is no filesystem, network, `require`, `process`, `fetch`,
timer, or `WebAssembly`. It runs in tau's own process, so a runaway script is bounded by the deadline rather than jailed
in a separate one.

Nested calls pass the same gates as a call the model makes directly: the active tool filter, the deny list, and the
plugin `before_tool_exec` hook, which can block a call or rewrite its arguments. Path grants, the mutation queue and
confirmation prompts work the same way they do for a direct call.

## Failure modes

| What the model sees | Cause |
| --- | --- |
| `codemode call failed: script is empty` | No code in the argument. |
| `codemode call failed: options line: ...` | Malformed `// @options` line, or an unknown key in it. |
| `Script error: ...` in the result | The script threw. Output produced before the throw is kept. |
| `Script error: ...deadline...`, `error_kind: codemode_timeout` | The deadline expired. Calls still running are reported cancelled. |
| `... may not call "codemode"` inside a rejection | The tool is in `deny_tools`. |
| `... is not available in this mode` | The tool exists but the active mode or skill allowlist excludes it. |
| `codemode: tool call limit of 100 reached` | `max_tool_calls` hit. Return what you have. |
