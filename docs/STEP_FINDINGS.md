# Steps — the shiftable ceiling is real but corpus-dependent, and unconfirmed (`crystal steps`, 2026-07-22, updated 2026-12-19)

Before this, every measurement targeted a tool's *output*. That output is already deterministic given
its input, so it was never the interesting variable. `crystal steps` measures the model's *next move*
instead.

## What a step is

A **step** is the visible state after tool call *k* → the model's tool call *k+1*. A move is a typed
tool call, so comparing moves needs no LLM judge. Each step is classed by where its argument text
came from:

| class | meaning |
|---|---|
| repeat | this exact move already happened: pure memoization |
| derived | every argument was verbatim in visible state: clipboard work |
| partial | some arguments visible, some authored |
| authored | no argument text was in prior state: the **judgment residual** |
| bare | no substantive argument text to attribute |

**Shiftable ceiling** = repeat + derived, an upper bound. It says the information was available. It does not say a rule exists that picks the right move, and no verifier has yet confirmed
any specific substitution.

## Two fixes the numbers depend on

- **Anti-circularity.** Visible state excludes the model's own prose. Counting that prose would let
  a model that announces its next move make the move look mechanical by construction. Only the user's
  prompt counts as given.
- **Bounded memory.** One transcript on the measuring host is 2.6 GB, and buffering whole files peaked
  at 1.8 GB RSS. Streaming pairs as they complete, with a one-record lookback, brings the peak to
  98 MB. `TestStreamerMatchesBuild` pins the streaming and buffered paths to identical output.

## Numbers

| run | transcripts | steps | repeat | derived | shiftable ceiling | judgment residual |
|---|---:|---:|---:|---:|---:|---:|
| first (b4b4a8c) | 588 | 362,074 | 24.8% | 5.7% | **30.5%** | 56.1% |
| rerun (Sep) | 2,309 | 463,486 | 8.7% | 5.5% | **14.2%** | 71.7% |

The rerun is not a replication. The corpus was never frozen, and the rerun swept in a second home
directory's 1,734 transcripts. Almost the whole drop is in **repeat**, and **derived** held steady at
about 5.5%. Neither number is settled. Why the larger corpus repeats less is unchecked; the
untested guess is that it holds fewer long sessions that rerun the same survey. A frozen corpus run
twice is the measurement that would decide it.

By shape (first run): Grep→Read is 82% shiftable and Bash→Bash is 78% authored.

## Is a step too small a unit?

A step is too atomic to hand to a cheap executor ("do the next Read"). The candidate unit above it is
a mechanical run bounded by two authored steps. `crystal steps` measures this deterministically
(0a7fbfb). The gap accounting was corrected to open and close on run boundaries (e5017ef), and a
shuffle null model (permute each session's own class sequence) separates real ordering from averaging
artifacts. On the rerun corpus, 33.7% of authored runs have length 1. The mean mechanical interior
between two authored runs is 0.3 steps: the residual rarely leaves long mechanical stretches between
decisions.

The step-vs-episode comparison stopped there, by choice. The workflow-level unit is now measured
top-down instead: `crystal episodes` ranks recurring prompt-to-prompt workflows on every cost axis and
measures a replacement before and after. That is where the current work is.
