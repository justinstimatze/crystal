# crystal as a multi-axis optimizer — design note (2026-12-19)

Status: proposal. Nothing here is built unless it says so.

## Why the built examples keep coming out trivial

Every shipped result (`guard`, `triage`, `dispatch`, the serve library) has the
same two narrow choices baked in:

- **Unit = one tool call.** A `git add -A` command, a Bash command string.
- **Objective = one axis.** Push it to deterministic code, and treat everything
  else (latency, privacy, availability, verifier cost) as commentary.

At that unit and that objective, the only things that fully crystallize are
trivially mechanical, so the output is a rule table. A better rule won't change that. Changing both choices will.

## The shape

**Unit: a recurring workflow as a typed graph.** Borrow the vocabulary of arXiv
2611.36322 (trace → graph of EXECUTE / DECIDE / GENERATE nodes):

| node | what it is | cheapest credible cell | how it's verified |
|---|---|---|---|
| EXECUTE | a side effect or lookup with a fixed shape | deterministic code, memoized | exact output match |
| DECIDE | a choice among candidates declared *before* the run | small/decision model with constrained output (Haiku, Qwen-7B, Jev-style decision models) | answer ∈ candidates, agreement with labels; out-of-set = failure |
| GENERATE | open-ended authored text/code | frontier, or a recipe run by an open ~32B | the chore's own verifier (tests, behavioral contract, semantic support) |

crystal's `steps` / episode work is the *discover* half of this (where do
recurring graphs start and end in one person's sessions). The papers compile one
graph to one cheaper target; they don't choose placement or keep choosing.

**Decision variable: per node, a (rung, cell) assignment.** Rung from the recipe
ladder (memory → plan → recipe → pseudocode → code); cell from the execution menu
(executor × placement, `EXECUTION_MENU.md`).

**Objective vector, measured per (node, cell):**

- quality — pass rate against the node's verifier (hand labels, never a judge model)
- money — $/call
- latency — p50 and p95
- leaves — what data exits the box (this machine / house box / you-operated cloud / vendor)
- availability — is the cell up right now (when the house 3080 is off, the router skips that lane and nothing blocks)
- variance — determinism of output
- verifier cost — what it costs to check this cell's answer (fable's reframe: a
  shift is worth it where verifying costs less than the judgment it replaces)

**A policy over the vector.** No single scalar score. Hard constraints first: `leaves(cell) ≤ data class of
the node` and `pass ≥ bar`. Among the cells left, a stated preference order
(the gravitational pull: cheaper, more deterministic, more local). Output per
node: the Pareto set, the chosen cell, and an **ordered lane list** for failover
(mayor's Alpha design: fail over only before the first output chunk, hedge a hung
lane after ~p95, escalate to a different model only manually).

**Dynamics.** Recurrence funds exploration: shadow-run the next-cheaper cell on a
sample of live instances and score it with the verifier. Drift demotes (already
built: `hook-loop`). Per node this is a bandit whose arms are cells.

## What exists vs. what's missing

Exists: the menu (`EXECUTION_MENU.md`), rung × executor transfer harness
(`transfer`), deterministic gate + cheap residual (`triage`), memoized serve tier
(`library`, `library-hook`), drift demotion across processes (`hook-loop`),
open-model compute on Modal (`modal/openmodel_server.py`), a third-party open-model gateway,
step decomposition (`steps`).

Missing:

1. A single measured table of (node, cell) → objective vector. Today the numbers
   live in a dozen FINDINGS docs, measured on different chores.
2. The router that consumes that table, with lane-list failover.
3. A leaves classification for nodes and cells.
4. The graph unit itself (discovery stops at steps and tool calls).

The lit review is in `docs/LIT_OPTIMIZER_AXES.md`. Its biggest warning: arXiv 2609.01345 measured verifier false-accept rising 0.12 → 0.55 as the student got stronger, so hand labels stay the ground truth.

## Decision-model cells

Routers that already log (model, latency, cost) per call but no quality signal are input rows for nodes crystal didn't discover itself; crystal's contribution is the quality column.

Decision models are a cell class built for DECIDE nodes: one forward pass returns a probability per option and no prose, so abstain becomes a threshold on calibrated confidence instead of a parsed "unknown". Jev (TypeSafe, closed, OpenRouter) is third-party leaves. Clef (Cloudflare, Apache-2.0 weights) and Kev (Apache-2.0, 0.8B–27B, fine-tunable on Modal for about $1 per the README) can run on our own Modal, which makes them owned-cloud and transcript-eligible. Fine-tuning Kev-4B on `detClassify`'s covered labels is the concrete route from "rule covers 77%" to "a cheap model trained on the rule covers the residual", with Opus agreement on the residual as the check.

## First build: `crystal frontier`

Given a chore (instances + verifier) and a list of candidate cells, run each cell
on a small n, emit structured rows (quality, $, p50/p95, leaves, up/down), and
print the Pareto set plus the lane list the policy would pick. Pilot on a DECIDE
node, because DECIDE is the cheapest node type to verify and the one where a
cheap model has the best chance: the residual of `triage` (Bash commands its
deterministic rules don't cover, closed category set).

What it would fail at: with n ≈ 30 per cell, pass-rate differences under ~15
points are noise; and the closed-set DECIDE is the easy end, so a good result
there says nothing yet about GENERATE nodes.

### First run: the verifier was the weakest cell

Covered n=40, residual n=30, frozen snapshot of 66,822 unique commands, data class `transcript` (so a third-party gateway cell would be excluded before any call).

| cell | leaves | agrees with rule (covered) | agrees with Opus (residual) | p50 ms | $/1k |
|---|---|---|---|---|---|
| rule | none | 1.00 (by construction) | abstains | 0 | 0 |
| Haiku | vendor-session | 0.57 | 0.70 | 597 | 0.14 |
| Sonnet | vendor-session | 0.57 | 0.83 | 917 | 0.43 |
| Opus | vendor-session | 0.55 | 1.00 (reference) | 972 | 0.89 |
| Qwen2.5-7B on Modal | owned-cloud | 0.75 | 0.63 | 389 | unpriced |

No model clears the 0.90 bar against the rule, so the lane list is the rule alone. Reading the 18 covered commands where Opus disagreed (`--dump`) shows the rule made most of those errors: `sed -n` printing is labelled `file-edit`, any `cd X && …` is labelled `nav` whatever runs after the `cd`, and `go install … && <run the tool>` is labelled `install`. The rest are taxonomy ambiguity (a GitHub CLI read is `network` to the rule and `git` to every model). My reading puts the rule at roughly 13 wrong of 40, That count is my own reading; no person has hand-labelled these commands.

Consequences for the design:

1. Agreement with the deterministic tier is not quality. A covered pool scored against the rule rewards cells that share the rule's bugs; the 7B model "beat" Opus on that column partly by labelling `cd X && …` as `nav` too.
2. The policy trusted its label source, so it picked the least accurate cell. The quality column needs labels independent of every cell, as the design already says; the pilot cut that corner and the run shows the cost.
3. The category set has no written definitions, so part of the disagreement comes from the prompt and would persist with any executor.

Next: a labelled set with written category definitions, labels independent of the rule, then rerun. A synthetic command set written to those definitions is public data, which also lets the third-party cells run.

### Second run: written definitions, hand labels

`crystal frontier --labels testdata/frontier/labelled.jsonl --data-class public [--define]` scores every cell against 137 synthetic commands labelled from `docs/TRIAGE_CATEGORIES.md`. The rule fires on 84 of them and gets 0.92 of those right; it abstains on the other 53.

| cell | acc, names only | acc, with definitions | p50 |
|---|---|---|---|
| rule | 0.56 (0.92 where it fires) | same | 0 |
| Haiku | 0.80 | 0.89 | ~600 ms |
| Sonnet | 0.82 | 0.96 | ~1 s |
| Opus | 0.84 | 0.99 | ~960 ms |
| Qwen2.5-7B on Modal | 0.80 | 0.86 | 400–600 ms |
| 70B open model, third-party gateway | 0.60 | 0.80 | ~430 ms |
| rule, then Sonnet | 0.91 | 0.95 | 0 / 1.1 s |

Writing the definitions down was worth more than any change of tier: it lifted every model cell by 6 to 20 points. Once the definitions are in the prompt, the rule is the weak link in every cascade (rule then Opus 0.94, Opus alone 0.99), so the rule needs the same definitions before it earns its zero-cost lane. Caveat: the labels were written by a Claude model, so the Anthropic cells' scores are likely flattered against the open models'.
