# Lit review — optimizer axes (2026-12-19)

Scope: 2024 to Dec 2026, for the multi-axis optimizer in `OPTIMIZER.md`. Every id below was loaded at arxiv.org/abs on this date; numbers are the authors' abstract claims (almost all unreviewed preprints, several single-author). Not repeated: 2611.36322, FlashScript, TraceCompiler, PreAct, RouteLLM, Wahi, Blueprint-First, Plan-Caching, Workflow-Memory, DGM.

## 1. Multi-objective and online routing

- **ParetoBandit**, arXiv 2604.00136 (Taberner-Miller, 2026). Contextual-bandit router with an online primal-dual budget pacer and geometric forgetting; budget held within 0.4%, +0.071 quality after price/quality shifts, a cold-started model integrated in ~142 steps (1,824 prompts, 3 models). Steal: the hot-swap registry with budget-controlled exploration is the "new cell appears" case, and forgetting is the drift handler for per-node arms. Differs: one scalar cost ceiling, no latency, privacy or availability axes.
- **BaRP**, arXiv 2510.07429 (Wei et al., 2025). Routing as a contextual bandit trained on partial (chosen-arm-only) feedback, with a preference vector that moves the accuracy/cost trade-off at inference; +12.46% over offline routers. Steal: train under the same partial feedback the live system sees. Differs: preference vector is a soft scalarization; crystal wants hard constraints first.
- **LQM-ContextRoute**, arXiv 2605.14241 (Chu et al., 2026). Argues additive latency+quality rewards pick fast bad arms, so ranks by quality per unit of service capacity; up to +18 pp accuracy over SW-UCB in a high-heterogeneity setting. Steal: direct support for "no single scalar". Differs: routes among equivalent tools, quality feedback is LLM-as-judge (crystal: hand labels only).
- **Correlation-aware bandits with surrogate rewards**, arXiv 2607.09015 (Sridhar et al., 2026). Pools cheap surrogate signals with true rewards, robust to surrogate misspecification, with regret bounds. Steal: a way to use the cheap deterministic verifier as surrogate and sparse hand labels as truth, without letting the surrogate contaminate. Differs: no numbers in abstract; accuracy-cost only.
- **Gap**: none of the four has a hard data-class constraint, a failover lane list, or verifier cost as an arm attribute.

## 2. Verifier-gated cascades, abstention

- **Cheap Verifiers, Large Blind Spots**, arXiv 2609.01345 (Rajput et al., 2026). Verifier-accepted wrong answers (beta) rise 0.12 to 0.55 as the student grows 0.5B to 32B; a frontier verifier gets beta to ~0.05 but escalates 46% of hard MATH queries; metrics read through the verifier showed 3% error while true error reached 32%. Steal: the strongest warning in the set. A shadow-run must be scored by an independent label slice, never by the gate it feeds. Differs: studies fine-tuning loops, not placement.
- **Cost-Saving LLM Cascades with Early Abstention**, arXiv 2502.09054 (Zellinger et al., 2025). A small model abstains early when the larger one would too (correlated errors); 13.0% cost cut, 5.0% lower error over six benchmarks. Steal: a per-node abstain outcome that skips downstream cells. Differs: uses model confidence, not a task verifier.
- **Cascaded LMs for Human-AI Decision-Making**, arXiv 2506.11887 (Fanconi, van der Schaar; NeurIPS 2025). Deferral and abstention policies, adapted online from human feedback. Steal: "human" as the last lane in the list. Differs: confidence-based, no numbers in abstract.
- **UCCI**, arXiv 2605.18796 (Kotte, 2026). Isotonic-calibrated per-query error from token margins, threshold by constrained cost minimization; 31% cost cut at micro-F1 0.91 on 75k NER queries (4B vs 12B). Steal: calibration, and a closed-label task like crystal's DECIDE pilot. Differs: single task, single author.
- **Conformal Cascade**, arXiv 2607.25018 (Dou et al., 2026). Defers unless the conformal prediction set is a singleton; coverage at least 1-K*alpha, 18 multiple-choice benchmarks. Steal: a guarantee that fits closed-set DECIDE nodes; the abstract says open-ended generation is future work, which is exactly GENERATE.
- **Inter-Cascade**, arXiv 2509.22984 (Wu et al., 2025). The strong model leaves a reusable strategy after each deferral, cutting strong calls by up to 48.05% and fees up to 49.63%. Steal: closest published relative of recipe sedimentation behind a cascade. Differs: no drift demotion, "up to" figures.

## 3. Privacy and placement

- **PRISM**, arXiv 2511.22788 (Zhan et al., AAAI 2026). Edge profiles entity-level sensitivity, soft gate picks cloud/edge/collaborate, adaptive local DP; energy and latency 40-50% of uniform-protection baselines. Steal: per-input sensitivity instead of one policy. Differs: crystal classifies the node and cell, not the token, and has no DP step.
- **SWARM-LLM**, arXiv 2606.14711 (Dahshan et al.). Per query: local, peer SLMs, or cloud, from uncertainty and safety signals; cloud on about a quarter of queries. Steal: three-way placement with peers. Note: arXiv page dates it 22 Apr 2026 though the id reads June; check before citing.
- **Privacy-Preserving LLMs Routing (PPRoute)**, arXiv 2604.15728 (Wu et al., 2026). MPC so the router itself never sees the prompt; matches plaintext routing, ~20x faster than naive MPC. Differs: crystal's router runs inside the trust boundary, so this matters only if routing moves to a gateway.
- **Sensitive-Topic Leakage Through Routing Metadata**, arXiv 2610.09981 (Chen, 2026). Router decisions logged without content leak topic: medical requests reached the strong model 31 points less often (post hoc); a log attack reached AUC 0.73. Steal: the lane choice is itself a leak, so the leaves classification should cover routing logs. Many results exploratory.

## 4. Availability, failover, hedging

The literature is thin. No loaded arXiv paper evaluates request-level hedging plus failover across LLM providers.
- **HACO**, arXiv 2607.19215 (Li, Du, 2026). Per role request, adds candidate agent instances until a target success probability is reached, updating estimates from traces; abstract claims fewer tokens and less latency than all-parallel, no numbers. Steal: stop-adding-lanes-at-target-reliability, a principled version of "hang then hedge". Differs: agent instances, not model lanes.
- **SkyServe**, arXiv 2411.01438 (Mao et al., EuroSys 2025). SpotHedge spreads replicas over regions and clouds and falls back to on-demand; 43% cheaper, P50/P90/P99 improved 2.3x/2.1x/2.1x. Steal: availability as a policy with an explicit cheap-lane-plus-fallback structure. Differs: replica level, not request level.
- Hedging after ~p95 and failing over only before the first output chunk are not backed here by any paper I loaded; I found only practitioner blogs, which I did not load.

## 5. Drift, invalidation, decay

- **Skill Drift Is Contract Violation**, arXiv 2605.10990 (Fan et al., 2026). Extracts executable environment contracts from skills; 0 false alarms in 599 no-drift cases versus 40% for contract-free probes, 86% precision on 49 real skills; repair 10% to 78% with localization. Steal: store the assumptions a recipe was authored under and check those before demoting on outcomes alone.
- **When Agent Skills Go Stale**, arXiv 2611.22525 (Akgul et al., 2026). Stale skills cost over 10 pp accuracy or ~40% more execution cost; success can stay flat while savings erode; replay checks from successful runs with no model calls. Steal: demote on cost erosion, not only on wrong answers.
- **Library Drift**, arXiv 2605.19576 (Zhang et al., ICML FAGEN workshop 2026). Outcome-driven retirement plus a cap on active skills; premature retirement hurts (-0.019). Steal: retire on outcomes with a cap; caution on over-demotion.
- **Surplus**, arXiv 2611.02498 (Cui et al., 2026). Semantic cache holds an error budget under drift using free labels from every LLM call; vCache used only 12-55% of its budget; 40% more hits on shuffled streams. Steal: shadow-run labels are free drift labels.
- **FreshCache**, arXiv 2607.04281 and **Invalidation Contracts**, arXiv 2609.00243: per-tier staleness budgets and version-stamped row-level invalidation respectively. Both handle external-data staleness; neither handles model drift.

## 6. Mining recurring workflows

- **Automata from Agent Traces**, arXiv 2608.23670 (Cho et al., 2026). A corpus of traces merged into a 7-43 state FSM, fitness 0.997 or higher, beats Agent Workflow Memory on next-step prediction, failure AUROC up to 0.94, partial-trace monitor. Steal: the FSM as the graph unit and an online monitor for early stop; the finding that structure reflects the harness more than the model supports model-agnostic recipes. Differs: pooled corpora, not one person's sessions.
- **AgentEval**, arXiv 2607.06873 (Lin et al., Briand, 2026). Mines a directly-follows workflow graph from conversations for boundary testing. Steal: replay-to-node plus perturbation as a way to test a node alone. Differs: testing, not optimization.
- Little else uses classic process mining on agent logs; per-user episode segmentation (crystal's `steps`) looks open.

## Closing: covered versus unclaimed

Well covered (adopt): online bandit routing with budget pacing and drift (1), calibrated and conformal deferral (2), sensitivity-gated edge/cloud routing (3), skill staleness detection and retirement (5).

Thin: hedging and failover for model lanes (4); no paper found. Open-ended-output verification is explicitly deferred by conformal work (2).

Unclaimed as a combination, to the extent this search showed: (a) one policy with hard data-class and pass-bar constraints over (quality, $, p50/p95, leaves, availability, variance, verifier cost) producing a Pareto set plus an ordered failover lane list; (b) checking cost carried as a per-cell attribute; (c) per-node placement inside a mined graph, with shadow-run exploration funded by recurrence; (d) hand-label-only scoring, which 2609.01345 supports. Caveat: absence in a limited search is not proof; the weakest-searched axes are 4 and 6.
