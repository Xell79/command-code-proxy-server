# CommandCode model notes

These notes are not the proxy catalog. `GET /v1/models` is built from
`internal/proxy/model.go` plus the background fetch of
`https://commandcode.ai/docs/reference/cli/models` (every 6 hours,
static fallback, 5 minute retry). Alias mapping is in `MapModel`.

The tables below were copied from an older Command Code CLI bundle
(`cli.mjs`, advertised as v1.53.0). They are stale relative to the
pinned CLI fallback in this repo (`internal/version.Baseline` is
`1.96.2`). Do not treat pricing, context windows, or reasoning tiers
here as current. Confirm them on the official model pages before
relying on them. The proxy does not enforce these tiers.

## Reasoning Effort Support

CommandCode upstream accepts reasoning levels strictly through the
`reasoning_effort` parameter inside `params`. Valid tiers are limited to
`low`, `medium`, `high`, `xhigh`, and `max`.

Values such as `none`, `off`, or `disabled` are **not supported** by the
CommandCode API schema validator and return HTTP 400 Bad Request.

The following 45 models support adjustable reasoning effort:

| Model ID | Supported Reasoning Efforts |
|---|---|
| **Anthropic** | |
| `claude-sonnet-5` | `low`, `medium`, `high`, `xhigh`, `max` |
| `claude-sonnet-4-6` | `low`, `medium`, `high`, `xhigh`, `max` |
| `claude-fable-5-1` | `low`, `medium`, `high`, `xhigh`, `max` |
| `claude-fable-5` | `low`, `medium`, `high`, `xhigh`, `max` |
| `claude-opus-5` | `low`, `medium`, `high`, `xhigh`, `max` |
| `claude-opus-4-8` | `low`, `medium`, `high`, `xhigh`, `max` |
| `claude-opus-4-7` | `low`, `medium`, `high`, `xhigh`, `max` |
| **OpenAI** | |
| `gpt-6-astra` | `low`, `medium`, `high`, `xhigh`, `max` |
| `gpt-5.6-sol` | `low`, `medium`, `high`, `xhigh`, `max` |
| `gpt-5.6-terra` | `low`, `medium`, `high`, `xhigh`, `max` |
| `gpt-5.6-luna` | `low`, `medium`, `high`, `xhigh`, `max` |
| `gpt-5.5` | `low`, `medium`, `high`, `xhigh` |
| `gpt-5.4` | `low`, `medium`, `high`, `xhigh` |
| `gpt-5.3-codex` | `low`, `medium`, `high`, `xhigh` |
| `gpt-5.4-mini` | `low`, `medium`, `high` |
| **DeepSeek** | |
| `deepseek/deepseek-v4-pro` | `high`, `max` |
| `deepseek/deepseek-v4-flash` | `high`, `max` |
| `deepseek/deepseek-v4-flash-vision-exp` | `high`, `max` |
| `deepseek/deepseek-v4-flash-fast` | `low`, `high`, `max` |
| `deepseek/deepseek-v4.1-flash` | `low`, `high`, `max` |
| **Google** | |
| `google/gemini-3.8-flash` | `low`, `medium`, `high` |
| `google/gemini-3.7-flash` | `low`, `medium`, `high` |
| `google/gemini-3.6-flash` | `low`, `medium`, `high` |
| `google/gemini-3.5-flash` | `low`, `medium`, `high` |
| `google/gemini-3.5-flash-lite` | `low`, `medium`, `high` |
| `google/gemini-3.1-flash-lite` | `low`, `medium`, `high` |
| **Qwen** | |
| `Qwen/Qwen3.8-Max-0902` | `low`, `medium`, `xhigh` |
| `Qwen/Qwen3.8-Max` | `low`, `medium`, `xhigh` |
| `Qwen/Qwen3.8-27B` | `low`, `medium`, `xhigh` |
| `Qwen/Qwen3.8-Flash` | `low`, `medium`, `xhigh` |
| **Meta** | |
| `meta/muse-spark-1.1` | `low`, `medium`, `high`, `xhigh` |
| `meta/muse-spark-1.2` | `low`, `medium`, `high`, `xhigh` |
| `meta/muse-spark-1.2-contributor` | `low`, `medium`, `high`, `xhigh` |
| `meta/muse-spark-1.3` | `low`, `medium`, `high`, `xhigh`, `max` |
| `meta/muse-spark-1.3-contributor` | `low`, `medium`, `high`, `xhigh` |
| **Zhipu AI (GLM)** | |
| `zai-org/GLM-5.3` | `low`, `high`, `max` |
| `z-ai/glm-5.3-flash` | `low`, `high`, `max` |
| `zai-org/GLM-5.2` | `high`, `max` |
| **MiniMax** | |
| `MiniMaxAI/MiniMax-M3` | `low`, `medium`, `high` |
| `minimax/minimax-m3-free` | `low`, `medium`, `high` |
| **Moonshot AI** | |
| `moonshotai/Kimi-K3` | `low`, `high`, `max` |
| **xAI** | |
| `xai/grok-4.5` | `low`, `medium`, `high` |
| `xai/grok-4.6` | `low`, `medium`, `high`, `xhigh` |
| **Tencent** | |
| `tencent/hy4-preview` | `low`, `medium`, `high` |
| **Sakana** | |
| `sakana/fugu-ultra` | `high`, `xhigh` |

## Xiaomi MiMo Series Specifications

### `xiaomi/mimo-v2.5` (Standard)

- **Context Window**: 1,000,000 tokens (1M).
- **Input Modalities**: Text and image (`inputModalities: ["text", "image"]`).
- **Vision Support**: Native vision model. Serves as Command Code's default
  fallback model for vision tasks (`defaultFeatureModel.vision`).
- **Tool Calling**: Supported (`supportsDeferredTools: true`).
- **Reasoning Effort Control**: Not adjustable. The CLI reports:
  `MiMo V2.5 has no adjustable reasoning effort`.
- **Inference Behavior**: Deep Thinking is enabled by default at the upstream
  model provider. CommandCode API does not expose controls to turn off
  thinking on MiMo, so chain-of-thought tokens are always produced upstream.
- **Advertised Pricing (per 1M tokens)**:
  - Input: $0.14
  - Output: $0.28
  - Prompt Cache Read: $0.0028

### `xiaomi/mimo-v2.5-pro` (Pro)

- **Context Window**: 1,000,000 tokens (1M).
- **Input Modalities**: Text only (`isKnownTextOnlyModel: true`). Images are
  not routed to this model.
- **Tool Calling**: Supported (`supportsDeferredTools: true`).
- **Reasoning Effort Control**: Not adjustable.
- **Inference Behavior**: Deep Thinking is enabled by default upstream.
- **Advertised Pricing (per 1M tokens)**:
  - Input: $0.435
  - Output: $0.87
  - Prompt Cache Read: $0.0036
