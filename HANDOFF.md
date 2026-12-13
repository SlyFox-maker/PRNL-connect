# PRNL Connect Handoff

## LAB.4 — Connectivity Metrics & Knowledge Base

**Objective/result:** completed the source-linked connectivity evidence ledger and comparison contract on `feature/lab-4-connectivity-metrics`. No production behavior or new roadmap stage was added.

**Branch/worktree/base:** `/home/sly/PRNL Connect-lab4`, based on `e66c4e94359a4193fa1ff8df10df6ec7594523f6`; current branch tip remains that base until the final local checkpoint is created. The primary `/home/sly/PRNL Connect` main worktree and its untracked `.vscode/` remain untouched.

**Deliverables:** `docs/reports/connectivity-evidence.json` contains 27 privacy-safe, source-linked result groups and 18 mechanism/cross-cutting coverage entries. `docs/reports/lab-4-connectivity-metrics.md` documents evidence levels, comparison rules, valid matched baselines, limitations, and follow-up ownership. Canonical inventory/index, NAT Problem Knowledge Base, ROADMAP, `docs/roadmap.md`, and PROJECT_CONTEXT link to this evidence. Historical PSM 8/20 is explicitly invalidated; corrected packet result is 1/20. No cascade rate is inferred from independent experiments.

**Validation completed:** Python stdlib schema/content audit passed: 27 records, 18 coverage entries, 28 indexed mechanisms, 22 source files, 11 independently tracked outcomes, and bidirectional mechanism/evidence references. JSON parsing passed. `git diff --check` passed. No production Go source changed; Go suite, builds, WAN, and NAT experiments were correctly NOT RUN. Initial Graphify navigation and focused query are complete; run the final `--check`, `build`, and `--freshness` once after this handoff update.

**Invariants:** preserve source claims and evidence maturity; separate prediction match, packet delivery, ICE, transport, authenticated Direct/Relay, proof and applications; represent missing measurements as `UNKNOWN` / `NOT_MEASURED`; compare only matched conditions; retain Freeze/Data Plane refs and unrelated/user files. Do not push, merge, start LAB.5, or repeat experiments under this task.

**Next:** final Graphify cycle, repeat `git diff --check` and scope/status review, then create one clean local checkpoint. No further document edits after Graphify unless freshness is rerun.
