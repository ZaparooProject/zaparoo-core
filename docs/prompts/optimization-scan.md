Autonomous optimization loop for zaparoo-core. Read targets, pick the highest-priority gap, make a single change, measure, and keep or discard based on evidence.

## Setup

1. Read `docs/optimization-targets.md` to understand current targets and how changes are measured
2. Read `CLAUDE.md` for project rules and background agent constraints
3. Identify which optimization target has the largest gap between current and target

## Priority Order

If multiple targets are behind, work on the highest priority first:

1. **Fuzzy matching** — worst case 3x over target. See `docs/prompts/optimize-fuzzy-matching.md`
2. **Media indexing** — 1.3x over target. See `docs/prompts/optimize-indexing.md`
3. **Slug search** — within target at 500k (36ms); watch for regressions. See `docs/prompts/optimize-slug-search.md`
4. **Memory** — 2x over target. See `docs/prompts/optimize-memory.md`

Read the target-specific prompt for the area you're optimizing. It contains the exact files, functions, benchmarks, and constraints.

## Experiment Loop

For each optimization attempt:

### 1. Read the Code
Read the specific source files referenced in the target prompt. Understand the current implementation before proposing changes.

### 2. Propose a Single Change
One optimization per experiment. Keep changes small and focused. Don't combine multiple ideas — test them individually so you can attribute improvements accurately.

### 3. Implement the Change

Make your single, focused optimization.

### 4. Measure A/B

Compare the working tree against the commit the experiment started from, interleaved on this machine:

```bash
task bench-compare -- --base HEAD --bench 'BenchmarkAffected' --count 10 ./pkg/specific/
```

`--base HEAD` judges this experiment alone, even after earlier ones are committed on the branch. Without `--base` it compares against the merge base with `origin/main`, which judges the whole branch.

It builds both sides as test binaries, alternates them every round and prints the benchstat comparison. Never compare against numbers measured on another day or machine.

### 5. Decide: Keep or Discard

**Keep if ALL of**:
- Improvement >= 10% in the target metric (ns/op for latency, B/op for memory)
- Statistical significance: p < 0.05 in benchstat output
- No regressions > 5% in other benchmarks for the same package

**Discard if ANY of**:
- Improvement < 10%
- p >= 0.05 (not statistically significant)
- Causes regressions in other benchmarks
- Increases code complexity without proportional gain

If discarding: revert the change (`git checkout -- .`) and try a different approach.

### 6. Verify

If keeping the change:
- Run `task lint-fix` — must pass clean
- Run `task test` — all tests must pass
- Run the full package benchmarks (not just the targeted one) to check for regressions

### 7. Commit

Commit each optimization separately with a clear message:
- Format: `perf(<component>): <what changed>`
- Include the benchstat comparison in the commit message body
- If the change matters on MiSTer, measure it there with `scripts/device-perf/device-perf.sh` (A/B: base build, then changed build) and include those numbers

**You must commit your work in the worktree.** The maintainer will review your commits and cherry-pick changes individually during their review process. Uncommitted work is much harder to review.

## Scope Constraints

- Only modify source files in the component being optimized
- Never change benchmark code — benchmarks measure, they don't get optimized
- Never change test assertions to make tests pass — fix the code, not the tests
- Never add `nolint` directives without justification
- One optimization per commit
- Always run in a worktree or branch — never modify main directly

## MiSTer Performance

x86 numbers do not predict MiSTer numbers: the ratio between them ranges from about 50x for CPU work to over 1000x for a single commit to the SD card. Measure on the device instead, A/B, with `scripts/device-perf/device-perf.sh` or `task mister:bench`.

## Review Workflow

After you commit, the maintainer will:
1. Rerun the A/B comparison on their machine
2. Review each commit one at a time, staging approved changes
3. Commit with benchstat output in the PR description

This means your commits should be clean and self-contained — one optimization per commit, with a clear message explaining what changed and why.

## Reference

- Optimization targets and how to measure: `docs/optimization-targets.md`
- A/B comparison: `task bench-compare` (`scripts/bench-ab.sh`)
- Device scenarios: `scripts/device-perf/device-perf.sh`
- Target-specific prompts: `docs/prompts/optimize-*.md`
