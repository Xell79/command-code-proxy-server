# CommandCode Proxy Server

OpenAI-compatible proxy server for the CommandCode API.
It exposes `/v1/chat/completions`, `/v1/responses`, and
`/v1/models` so OpenAI-compatible clients can call
CommandCode models through a local HTTP server.

Repository: <https://github.com/Xell79/command-code-proxy-server>

Version: `v1.4.0`

Fork of <https://github.com/dev2k6/command-code-proxy-server>
with VPS hardening, protocol fixes, and optional thinking
passthrough. Tuned for a thin VPS host: one stripped
Go binary, no extra runtime dependencies.

## Features

- OpenAI-compatible chat completions and native Responses endpoints (`/v1/responses`)
- Responses API SSE streaming
  (`response.created`, `response.in_progress`,
  `response.output_item.added`, `response.content_part.added`,
  `response.output_text.delta`,
  `response.function_call_arguments.delta`). A normal finish is
  `response.completed`. Refusal, length, truncation, and upstream
  errors end as `response.incomplete`
- Transient upstream 5xx automatic retries (up to 3 attempts with linear backoff)
- Upstream throttle errors classified into OpenAI 429 semantics
  (`rate_limit_error` with `Retry-After` header, `insufficient_quota`)
- Hard ceiling clamping for `params.max_tokens`
  (capped at 200k to prevent upstream 400 errors)
- Unbounded streaming line parsing via `bufio.Reader`
  (handles oversized single-line events > 1 MB)
- Dynamic model catalog background refresher (every 6 hours) with static fallback
- `context_length` metadata exposed in `/v1/models` for client context window detection
- Multimodal Vision support (`image_url` data URLs and images
  translated to CommandCode format)
- Client disconnect detection with immediate upstream request cancellation (`r.Context()`)
- Extracts system prompts from both `system` and `developer` message roles
- Prompt cache token details passthrough (`prompt_tokens_details.cached_tokens`)
- Preserves `reasoning_content` in assistant messages across conversation turns
- Inline `<think>...</think>` tag extraction into `reasoning_content`
- OpenAI-compatible model list endpoint
- Short model name mapping, `command-code/` prefix stripping,
  and pass-through for unlisted models
- `thinking: {type: "disabled"}` and `reasoning_effort: "none"`
  forwarded as `enable_thinking: false`
- `/v1/responses` session chaining via `previous_response_id`
  (in-memory, 1h TTL, caller-scoped, not written to disk)
- Optional default upstream API key from `-api-key`, then
  `COMMAND_CODE_API_KEY`, then `COMMANDCODE_API_KEY`
- Per-request client key via `Authorization: Bearer <key>` or `x-api-key`
- Optional client key whitelist (`-auth-keys` / `CCP_AUTH_KEYS`)
  with constant-time comparison. A non-loopback bind refuses to
  listen without it. A whitelist key is not forwarded upstream.
- Upstream error bodies are not returned to the client or written to stderr
- Configurable host, port, and upstream `-base-url`
- Request body cap (32 MB), `ReadHeaderTimeout` (15s), `ReadTimeout`
  (60s, cleared after a generation body is buffered), and `IdleTimeout`
  (120s). `WriteTimeout` stays unset so SSE can outlive the read budget
- Empty, truncated, and error upstream streams are not reported as a
  successful `stop` / `completed`. Chat still ends with `[DONE]` after an
  explicit error frame. A finish event with no text is a real empty success
  only when the finish reason is a normal completion.
- Empty/null message content is normalized (never `"content": null`)
- Optional thinking/reasoning passthrough (`reasoning_content`)
- Startup resolution of `x-command-code-version` from npm
  (bounded 5s timeout, frozen for process lifetime, Baseline fallback)
- Checks GitHub tags for a newer proxy version and displays it
  next to the current version

## Upstream compatibility and subscriptions

The proxy uses the CLI's undocumented `/v1/generate` protocol, observed in
the published `command-code` 1.96.2 package. This protocol can change without
notice; matching the CLI's request headers does not guarantee access or resolve
every 403. The version header is resolved from npm at startup, with 1.96.2 as
the offline fallback; a future upstream minimum may require an update.

Command Code states that the Go plan is restricted to its own applications,
not third-party harnesses or scripts, and does not include Provider API access.
For supported third-party access, consult the official
[Provider API documentation](https://commandcode.ai/docs/provider) and
[Go plan restrictions](https://commandcode.ai/docs/plans/go). Access depends
on your plan, account, model, region, and upstream policies; this proxy does not
grant or guarantee entitlement.

## Requirements

- Go 1.26.2 or newer

## Run

```bash
go run main.go
```

Default server address:

```text
http://127.0.0.1:55990
```

## CLI options

```bash
go run main.go [options]
```

| Option | Default | Description |
| --- | --- | --- |
| `-host` | `127.0.0.1` | Bind address. Empty, `localhost`, `127.0.0.1`, and `::1` are loopback. `0.0.0.0` and `::` are not and refuse to listen without a client whitelist |
| `-port` | `55990` | Port to run the server on |
| `-api-key` | empty | Upstream CommandCode API key, kept server-side. Overrides the client key. Env: `COMMAND_CODE_API_KEY`, then `COMMANDCODE_API_KEY` |
| `-auth-keys` | empty | Comma-separated client keys allowed to call this proxy. Empty is an open proxy on loopback only. Env: `CCP_AUTH_KEYS` |
| `-base-url` | `https://api.commandcode.ai` | Override upstream base URL |
| `-version` | `false` | Print version and exit |

Examples:

```bash
# Run on default host and port
go run main.go

# Run on a custom port
go run main.go -port 8080

# Non-loopback bind. Load keys from a root-only file outside the repo.
# Do not pass secrets as -api-key or -auth-keys: they land in shell history.
# A missing whitelist refuses to listen. A whitelist without a server key
# does not call upstream.
set -a
. /etc/ccproxy.env
set +a
go run main.go -host 0.0.0.0

# Print version
go run main.go -version
```

## Build

Build a stripped binary for a thin VPS:

```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/command-code-proxy
```

Cross-compile:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o bin/command-code-proxy
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -ldflags="-s -w" -o bin/command-code-proxy-arm64
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" -o bin/command-code-proxy.exe
```

Do not commit release binaries. Deploy the stripped file only.

## API key behavior

1. **Client key** — `Authorization: Bearer <key>` or `x-api-key: <key>`
   from whoever calls this proxy. When `-auth-keys` (or `CCP_AUTH_KEYS`)
   is set, the key must match the whitelist (constant-time compare) or
   the request is `401`. An empty `Bearer` value is ignored so the
   `x-api-key` header can still supply the client key.
2. **Upstream key** — sent to `api.commandcode.ai` as `Authorization: Bearer`.
   A configured server key always wins:
   1. `-api-key`, else `COMMAND_CODE_API_KEY`, else `COMMANDCODE_API_KEY`
   2. otherwise the client key, and only when no whitelist is configured

A whitelist key is a local access token. It is not sent upstream. If a
whitelist is set and no server key is configured, chat and Responses
return `401` without calling upstream. An open proxy (no whitelist)
still forwards the client key.

`/v1/models` and `/health` do not need an upstream key. `/v1/models`
still requires a whitelisted client key when `-auth-keys` is set.
`/health` is unauthenticated. Chat and Responses return `401` when no
upstream key can be resolved.

Do not put real keys in shell history, unit files, command-line flags,
or this repository. Use a root-only environment file outside the tree,
or a secret store.

## Security notice

The process refuses to listen on a non-loopback host unless a client
whitelist is configured (`-auth-keys` or `CCP_AUTH_KEYS`). Loopback is
an empty host, `localhost`, `127.0.0.1`, and `::1`. `0.0.0.0` and `::`
are not loopback. An unparsable host is not loopback.

Loopback with an empty whitelist is still an open proxy: anything that
can reach that address can spend the upstream quota. Do not publish
loopback through a reverse proxy without an auth layer.

A whitelist without a server key does not forward the client key
upstream. Set `-api-key` or `COMMAND_CODE_API_KEY` for generation.

## Request size limit

Request bodies are capped at 32 MB. Larger uploads are
rejected with `413` instead of hanging.

## Deployment

### systemd (Linux)

See `systemd/ccproxy.service`. The published unit binds
`127.0.0.1:8327` and does not load a server-side upstream key.
The published unit is loopback and has no whitelist, so the client
`Authorization` or `x-api-key` header is forwarded upstream. Adding
a whitelist without a server key makes generation return `401`
instead of forwarding that key. Do not put `COMMAND_CODE_API_KEY` in the
unit file: a server key overrides the client key, and a unit
file is a poor place for a secret. If you need a server key,
load it from a root-only file outside this repository
(`EnvironmentFile=`) and keep that file out of git.

```bash
sudo useradd --system --home /opt/ccproxy --shell /usr/sbin/nologin ccproxy
sudo install -o ccproxy -g ccproxy -m 0755 bin/command-code-proxy /opt/ccproxy/command-code-proxy
sudo cp systemd/ccproxy.service /etc/systemd/system/ccproxy.service
sudo systemctl daemon-reload
sudo systemctl enable --now ccproxy
```

Suggested limits on a thin VPS: `MemoryMax=128M`,
`GOMAXPROCS=1` if you share the box.

`SIGTERM` / `SIGINT` stop new accepts and wait up to 30 seconds for in-flight
requests, then force-close the rest. The unit sets `TimeoutStopSec=40s` so
systemd does not kill the process during that wait. A generation longer than
the budget is cut off; it is not reported as a successful completion.

Put Caddy/nginx in front only if you need TLS. This process speaks HTTP.

## Endpoints

Also registered: `POST /chat/completions` (alias of
`/v1/chat/completions`). There is no `GET /v1/responses/{id}`
retrieval endpoint. `previous_response_id` is resolved only
from the in-memory store.

### Health check

```http
GET /health
```

Response:

```json
{"status":"ok"}
```

### List models

```http
GET /v1/models
```

Returns an OpenAI-compatible model list, including
`context_length` when this proxy knows the window. When a
client whitelist is configured, this endpoint requires a
valid client key. It does not require an upstream key.

### Chat completions

```http
POST /v1/chat/completions
```

Example non-streaming request:

`CCP_CLIENT_KEY` below is a shell variable you export first. It is
not a proxy setting. Do not paste a key into the command line.

```bash
curl http://127.0.0.1:55990/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer ${CCP_CLIENT_KEY}" \
  -d '{
    "model": "deepseek-v4-pro",
    "messages": [
      {"role": "system", "content": "You are helpful."},
      {"role": "user", "content": "Hello"}
    ],
    "stream": false
  }'
```

Example streaming request:

```bash
curl -N http://127.0.0.1:55990/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer ${CCP_CLIENT_KEY}" \
  -d '{
    "model": "deepseek-v4-pro",
    "messages": [
      {"role": "user", "content": "Write a short poem."}
    ],
    "stream": true
  }'
```

Thinking/reasoning (optional): send `reasoning_effort`
and/or `"thinking": {"type": "enabled"}`. Deltas arrive
as `delta.reasoning_content`.

## Parameter compatibility

Forwarded upstream: `model`, messages, `tools`, `temperature` (only when set),
clamped `max_tokens` / `max_completion_tokens` / `max_output_tokens`, and
`reasoning_effort` of `low`, `medium`, `high`, `xhigh`, or `max`.
`reasoning_effort` of `none` / `off` / `disabled` and `thinking.type=disabled`
set `enable_thinking: false` and do not send the invalid effort value.

Meaningful controls the upstream schema does not accept return HTTP 400
`invalid_request_error` with `error.param` set. That includes `tool_choice`
other than `auto`, `parallel_tool_calls: false`, `response_format` other than
`text`, a non-empty `stop`, `top_p` other than `1`, non-zero penalties,
`n` other than `1`, `logprobs: true`, and Responses `truncation` other than
`disabled`. SDK defaults (`auto`, `1`, `0`, empty `stop`, `n: 1`) are accepted
and omitted from the upstream body.

`user` and Responses `metadata` are accepted and not forwarded. `stream` is
honored locally; upstream is always streamed. `stream_options.include_usage`
defaults to included whenever upstream reported usage. `include_usage: false`
suppresses that object. Other `stream_options` keys are ignored.

A dropped stream is not replayed. Retries apply only to upstream HTTP 5xx
before any response body is forwarded.

## Supported model aliases

The proxy accepts full model IDs and short aliases:

| Alias | Maps to |
| --- | --- |
| `deepseek-v4-pro`, `deepseek-v4`, `deepseek-pro` | `deepseek/deepseek-v4-pro` |
| `deepseek-v4-flash`, `deepseek-flash` | `deepseek/deepseek-v4-flash` |
| `deepseek-v4.1-flash`, `deepseek-v4.1` | `deepseek/deepseek-v4.1-flash` |
| `deepseek-v4-flash-fast` | `deepseek/deepseek-v4-flash-fast` |
| `kimi-k3`, `kimi3` | `moonshotai/kimi-k3` |
| `kimi-k2.7-code`, `kimi2.7-code` | `moonshotai/kimi-k2.7-code` |
| `kimi-k2.7-code-highspeed` | `moonshotai/kimi-k2.7-code-highspeed` |
| `kimi-k2.6`, `kimi2.6` | `moonshotai/kimi-k2.6` |
| `kimi-k2.5`, `kimi2.5` | `moonshotai/kimi-k2.5` |
| `glm-5.3-flash` | `z-ai/glm-5.3-flash` |
| `glm-5.3` | `zai-org/glm-5.3` |
| `glm-5.2` | `zai-org/glm-5.2` |
| `glm-5.2-fast` | `zai-org/glm-5.2-fast` |
| `glm-5.1` | `zai-org/glm-5.1` |
| `glm-5` | `zai-org/glm-5` |
| `minimax-m3`, `minimax3` | `minimaxai/minimax-m3` |
| `minimax-m2.7`, `minimax2.7` | `minimaxai/minimax-m2.7` |
| `minimax-m2.5`, `minimax2.5`, `minimax` | `minimaxai/minimax-m2.5` |
| `mimo-v2.5-pro`, `mimo-pro` | `xiaomi/mimo-v2.5-pro` |
| `mimo-v2.5`, `mimo` | `xiaomi/mimo-v2.5` |
| `qwen-3.8-max-0902` | `qwen/qwen3.8-max-0902` |
| `qwen-3.8-max`, `qwen3.8-max` | `qwen/qwen3.8-max` |
| `qwen-3.8-27b`, `qwen3.8-27b` | `qwen/qwen3.8-27b` |
| `qwen-3.8-flash`, `qwen3.8-flash` | `qwen/qwen3.8-flash` |
| `qwen-3.7-max`, `qwen3.7-max` | `qwen/qwen3.7-max` |
| `qwen-3.7-plus`, `qwen3.7-plus` | `qwen/qwen3.7-plus` |
| `qwen-3.7-flash`, `qwen3.7-flash` | `qwen/qwen3.7-flash` |
| `qwen-3.6-max-preview`, `qwen3.6-max` | `qwen/qwen3.6-max-preview` |
| `qwen-3.6-plus`, `qwen3.6-plus`, `qwen3.6` | `qwen/qwen3.6-plus` |
| `longcat-2.0:free`, `longcat:free`, `longcat` | `meituan/longcat-2.0:free` |
| `laguna-s-2.1-free`, `laguna:free`, `laguna` | `poolside/laguna-s-2.1-free` |
| `ling-3.0-flash-sante:free`, `ling-sante:free`, `ling:free`, `ling` | `inclusionai/ling-3.0-flash-sante:free` |
| `step-3.7-flash`, `step3.7` | `stepfun/step-3.7-flash` |
| `step-3.5-flash`, `step3.5` | `stepfun/step-3.5-flash` |
| `gemini-3.8-flash`, `gemini3.8-flash` | `google/gemini-3.8-flash` |
| `gemini-3.7-flash`, `gemini3.7-flash` | `google/gemini-3.7-flash` |
| `gemini-3.6-flash`, `gemini3.6-flash` | `google/gemini-3.6-flash` |
| `gemini-3.5-flash`, `gemini-flash` | `google/gemini-3.5-flash` |
| `gemini-3.5-flash-lite`, `gemini-flash-lite` | `google/gemini-3.5-flash-lite` |
| `gemini-3.1-flash-lite` | `google/gemini-3.1-flash-lite` |
| `nemotron-3-ultra`, `nemotron` | `nvidia/nemotron-3-ultra-550b-a55b` |

Unknown model names are passed through unchanged.
The live catalog, when loaded, is checked before this table.
See `MODELS.md` for a separate, non-authoritative capability note.

## Project structure

```text
.
├── README.md
├── AGENTS.md
├── .env.example
├── go.mod
├── go.sum
├── main.go
├── systemd
│   └── ccproxy.service
└── internal
    ├── api
    ├── proxy
    ├── server
    ├── update
    └── version
```

## How it works

1. Client sends an OpenAI-compatible request to the local proxy.
2. The proxy extracts system messages, maps the model name,
   and converts messages to CommandCode format.
3. The proxy sends the request to `https://api.commandcode.ai/v1/generate`.
4. CommandCode streaming events are converted back
   to OpenAI-compatible SSE chunks or collected into a
   single JSON response.

## Version check

On startup and when running `-version`, the proxy calls:

```text
https://api.github.com/repos/dev2k6/command-code-proxy-server/tags
```

If the latest GitHub tag is newer than the current app
version, the version line is displayed as:

```text
v1.4.0 (latest: v1.x.x)
```

The comparison uses the upstream
`dev2k6/command-code-proxy-server` tag list, not this fork's
tags. A failed lookup is silent and the process still starts.

## CommandCode version header

The upstream request includes `x-command-code-version`.
`internal/version.Baseline` is `1.96.2`. Startup calls npm
(`registry.npmjs.org/command-code/latest`) once, with a 5 second
timeout, and freezes the result for the process lifetime.
If that lookup fails, `1.96.2` is sent. The request path does
not call npm. Bump `Baseline` when the offline fallback must
move.

## Logging and privacy

Access logs go to stderr. They record method, path, and duration.
They do not record the client address or the client key.

Generation logs record the mapped model, message count, body size,
and stream flag (`[REQ]` / `[REQ responses]`). They do not record
the client key, the prompt, or the upstream body.

Upstream HTTP failures are logged as a status code and a classified
type (`rate_limit_error`, `insufficient_quota`, or `api_error`). The
upstream sentence is not logged. A stream `error` event is logged as
that classified type only. A transport failure on the request itself
is logged as `Upstream request failed` with no error text, because
that text can embed the upstream URL. Catalog refresh failures are
logged without the response body. A health-write failure and a drain
deadline can still include the local error text.

The client does not receive the upstream body. A non-200 upstream
response is classified, then replaced with a fixed sentence
(`Upstream request failed.`, `Upstream rate limit exceeded.`, or
`Upstream quota exceeded.`). `Retry-After` is still set when the
classified body carries a retry delay. A 4xx status in the 400-499
range is preserved when it is not a classified throttle; other
non-200 statuses become `502`. A transport failure is `502` with
`Upstream request failed.` and does not include dial text. An idle
timeout uses `Upstream timed out before producing a response.`
Validation text that is empty, multi-line, or longer than 256
characters is replaced with `Invalid request.` The empty-upstream-body
case returns a fixed local sentence about context length, not an
upstream payload. A dropped or truncated stream uses its own fixed
local sentence.

`Proxy.Debug` still exists. `main.go` sets it from `debugLogging = false`.
No request path reads that field. There is no flag or environment
variable that turns body logging on. Do not add one for real prompts.

`previous_response_id` state stays in process memory and is not written
to disk. Entries last 1 hour, with at most 1000 retained. A conversation
is not stored when its JSON size is at or above 1 MiB, or when that size
cannot be measured. The process keeps at most 8 MiB of session JSON and
drops the oldest entries first. The stored owner is a SHA-256 of a fixed
prefix plus the client credential, not the credential. An empty credential
shares one owner. Any other caller, and a missing id, both produce
`Previous response not found.`

Do not ship stderr to a shared log service without a retention and
access policy. Logs can still contain the bind address, model ids,
and body sizes.

## Attribution and license

This tree is a fork of <https://github.com/dev2k6/command-code-proxy-server>
(owner `dev2k6`). The Go module path remains
`github.com/dev2k6/command-code-proxy-server`. Keep that attribution.
Do not present this fork as the original project.

Redistribution rights were not verified. Checked on 2026-12-16:

- This repository has no `LICENSE`, `NOTICE`, or `COPYING` file, and
  none appears in its git history.
- Local `upstream/main` matches GitHub `main` at 2026-07-11T18:38:52Z
  (`Merge pull request #1 from Dan1el-19/feat/extend-opensource-models`).
  That tree has no license file. Its root is `.gitattributes`,
  `.gitignore`, `README.md`, `bin`, `go.mod`, `go.sum`, `internal`,
  and `main.go`. The upstream README states no license grant.
- `GET /repos/dev2k6/command-code-proxy-server/license` returned 404.
  Repository metadata has `license: null`. The same `/license` lookup
  for `Xell79/command-code-proxy-server` returned 404. `contents/LICENSE`
  on the upstream default branch also returned 404.

Do not add a `LICENSE` file or name a license. Absence of a file is not
a grant of rights. Git history is not scrubbed by `.gitignore`;
already-published commits keep whatever they contained.
