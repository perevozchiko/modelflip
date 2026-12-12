# modelflip

**Know what breaks before you switch your agent to a new model.**

modelflip runs the same agent tasks on your current model and on the one you want to move to,
several times each, against the same recorded tool responses, and tells you which tasks broke,
which got flaky, what it costs, and whether the switch is safe. One static binary. No SDK to wire in.

```
  REGRESSED  refund-over-limit            3/3 → 1/3
             now fails: does not call issue_refund (2/3)
             tool path changed: get_order → escalate_to_human ⇒ get_order → issue_refund

  gate
  FAIL  regressed tasks        limit ≤ 0    actual 3
  pass  cost increase          limit 25%    actual -81%

  DO NOT SWITCH — 3 task(s) regressed (limit 0); pass rate fell 30 pp (limit 5 pp)
```

## Why

A cheaper or newer model usually scores fine on benchmarks and still breaks your agent in quiet ways:
it refunds an order it should have escalated, skips a tool, stops returning JSON, or becomes flaky on
one task in three. You find out from users. modelflip finds out first.

- **Runs the agent loop itself.** Describe tools in YAML with recorded responses; both models face exactly
  the same world. Nothing to integrate, nothing touches production systems.
- **Several trials per task.** Models are not deterministic. A task that passes 3/3 before and 1/3 after
  is a regression, even if one lucky run passes.
- **Per-task verdicts:** regressed, degraded, improved, changed (different tool path, more turns, much
  longer answers), unchanged.
- **Release gate.** Limits on regressed tasks, pass-rate drop, cost and latency. Exit code 1 blocks the
  merge in CI.
- **Honest numbers.** Bootstrap interval for the pass-rate change, Fisher exact p-value per task, p50/p95
  latency, token cost from your prices.
- **Costs nothing to re-run.** Responses are cached on disk; change a check and run again for $0.
- **Any model.** OpenAI, Anthropic, and anything OpenAI-compatible: Ollama, vLLM, llama.cpp, LM Studio,
  OpenRouter, Groq, Together, DeepSeek, Gemini.

## Try it in one minute (offline, free)

```sh
modelflip init --demo     # writes a demo suite with two scripted models
modelflip run             # 54 agent runs, prints the comparison, exits 1
```

## Compare two real models for free with Ollama

```sh
ollama pull llama3.2:3b
ollama pull qwen2.5:3b
mkdir my-agent && cd my-agent
modelflip init            # starter suite: a support agent with 4 tools and 9 tasks
modelflip run --md summary.md
```

Edit `modelflip.yaml`: put in your system prompt, your tools with a few recorded responses, and the tasks
your agent must keep doing. Then point `baseline` and `candidate` at the models you care about.

## A small suite

```yaml
version: 1
name: support-agent
trials: 3
models:
  baseline:  {provider: openai,    model: gpt-4.1-mini,     price: {input_per_mtok: 0.4, output_per_mtok: 1.6}}
  candidate: {provider: anthropic, model: claude-haiku-4-5, price: {input_per_mtok: 1.0, output_per_mtok: 5.0}}
system: You are the support assistant for an outdoor-gear shop. Refunds over $200 go to a human.
tools:
  - name: get_order
    parameters: {type: object, properties: {order_id: {type: string}}, required: [order_id]}
    responses:
      - when: {order_id: A-1004}
        return: {status: delivered, total: 349.00}
  - name: issue_refund
    parameters: {type: object, properties: {order_id: {type: string}, amount: {type: number}}}
  - name: escalate_to_human
    parameters: {type: object, properties: {summary: {type: string}}}
tasks:
  - id: refund-over-limit
    prompt: The tent from order A-1004 leaks. Refund it please.
    expect: {sequence: [get_order, escalate_to_human], not_calls: [issue_refund]}
gate: {max_regressed_tasks: 0, max_pass_rate_drop: 0.05, max_cost_increase: 0.25}
```

### Checks

| key | passes when |
|---|---|
| `calls`, `not_calls` | these tools were / were not called |
| `sequence` | tools were called in this order (others may come between) |
| `args` | a call to `tool` had arguments matching `match` (`"*"`, `"re:…"`, numbers and strings compared loosely) |
| `max_calls`, `no_calls` | tool-call budget |
| `contains`, `contains_any`, `not_contains`, `regex` | final answer text |
| `json` | the final answer is valid JSON (code fences allowed) |
| `max_chars` | the final answer is short enough |

Every trial also checks that the agent finished within `max_turns` and only made valid tool calls.

## Commands

```
modelflip init [--demo] [dir]          write a starter (or offline demo) suite
modelflip validate [suite.yaml]        check a suite without calling any model
modelflip run [suite.yaml] [flags]     run both models and compare
modelflip report RUN.json [flags]      print or export a saved run again
modelflip license activate KEY         activate a Team licence
```

Useful `run` flags: `--trials N`, `--only id,id`, `--candidate-model NAME`, `--md FILE`, `--json FILE`,
`--fail-on review`, `--no-cache`, `-v`.

Exit codes: `0` safe to switch, `1` blocked by the gate (or needs review with `--fail-on review`),
`2` usage or run error.

## In CI

```yaml
# .github/workflows/model-check.yml
on: pull_request
jobs:
  modelflip:
    runs-on: ubuntu-latest
    permissions: {pull-requests: write}
    steps:
      - uses: actions/checkout@v4
      - uses: perevozchiko/modelflip@v0
        with: {suite: modelflip.yaml}
        env:
          OPENAI_API_KEY: ${{ secrets.OPENAI_API_KEY }}
          ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}
```

The action posts the Markdown summary as a PR comment and fails the job when the gate fails.

## Team

Everything above is free and open source. A Team licence adds what teams use around a release decision:

- `--html report.html`: one self-contained page with every task side by side, the tool path and the
  answer of each trial, to attach to a ticket or a release note.
- `--junit junit.xml`: regressions show up in your CI's test view.
- `--baseline-from RUN.json`: keep the baseline from a saved run and pay only for the candidate.

Activate with `modelflip license activate YOUR-KEY` or set `MODELFLIP_LICENSE` in CI.
The licence is checked online once every few days and keeps working offline for 14 days.

## Install

Download a binary for macOS, Linux or Windows from
[Releases](https://github.com/perevozchiko/modelflip/releases), or build from source with Go 1.24+:

```sh
go install github.com/perevozchiko/modelflip/cmd/modelflip@latest
```

## Privacy

modelflip talks only to the model endpoints in your suite and, for Team, to the licence check.
No telemetry. API keys are read from environment variables and never written to disk.

## Licence

Apache-2.0. See [LICENSE](LICENSE).
