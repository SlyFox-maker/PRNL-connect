#!/usr/bin/env python3
"""Build a local Graphify graph from PRNL's reviewed, tracked-file allowlist."""

from __future__ import annotations

import argparse
import hashlib
import importlib.metadata
import importlib.util
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import time
from collections import Counter
from pathlib import Path, PurePosixPath

sys.dont_write_bytecode = True

ROOT = Path(__file__).resolve().parents[1]
EXPECTED_GRAPHIFY_VERSION = "0.9.53"
ROOT_DOCS = {
    "AGENTS.md",
    "ARCHITECTURE.md",
    "CHANGELOG.md",
    "GLOSSARY.md",
    "HANDOFF.md",
    "PROJECT_CONTEXT.md",
    "README.md",
    "ROADMAP.md",
    "THIRD_PARTY_NOTICES.md",
}
PYTHON_SOURCES = {
    "scripts/research_harness.py",
    "scripts/test_research_harness.py",
    "scripts/graphify_project.py",
}
LAB_DOCS = {"lab/README.md", "lab/AGENTS.md"}
LOCAL_SKILL = ".agents/skills/graphify/SKILL.md"
REPORT_PATH = "docs/graphify-integration.md"
MECHANISM_INDEX_PATH = "docs/reports/research-to-production-index.json"
MECHANISM_STATUSES = {"Production", "Lab-only", "PoC", "Research-only", "Deferred"}
FORBIDDEN_SUFFIXES = {
    ".7z", ".credentials", ".dll", ".dylib", ".exe", ".key", ".log",
    ".pem", ".p12", ".pfx", ".prof", ".so", ".test", ".tgz", ".token",
    ".zip",
}
SENSITIVE_PATTERNS = {
    "private-key block": re.compile(rb"-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----"),
    "AWS access key": re.compile(rb"\bAKIA[A-Z0-9]{16}\b"),
    "GitHub access token": re.compile(rb"\bgh[pousr]_[A-Za-z0-9]{20,}\b"),
    "OpenAI-style access token": re.compile(rb"\bsk-[A-Za-z0-9_-]{24,}\b"),
    "Slack access token": re.compile(rb"\bxox[baprs]-[A-Za-z0-9-]{20,}\b"),
    "JWT-like token": re.compile(
        rb"(?<![A-Za-z0-9_-])[A-Za-z0-9_-]{24,}\.[A-Za-z0-9_-]{24,}"
        rb"\.[A-Za-z0-9_-]{16,}(?![A-Za-z0-9_-])"
    ),
    "literal bearer credential": re.compile(
        rb"(?i)\bBearer\s+[A-Za-z0-9._~-]{24,}"
    ),
}
MAX_FILE_BYTES = 2 * 1024 * 1024
MAX_CORPUS_BYTES = 20 * 1024 * 1024
HTML_NODE_LIMIT = 5000
OUTPUT_FILES = {".prnl-graphify-managed", "graph.json", "GRAPH_REPORT.md", "graph.html", "input-manifest.json"}


def _maybe_reexec_with_graphify_python() -> None:
    """Use the interpreter behind the isolated Graphify executable if needed."""
    if importlib.util.find_spec("graphify") is not None:
        return
    executable = shutil.which("graphify")
    if executable:
        try:
            first_line = Path(executable).open(encoding="utf-8").readline().strip()
            if first_line.startswith("#!"):
                words = shlex.split(first_line[2:])
                if words and Path(words[0]).is_file():
                    interpreter = words[0]
                    os.execv(interpreter, [interpreter, "-B", str(Path(__file__).resolve()), *sys.argv[1:]])
        except (OSError, ValueError):
            pass
    raise SystemExit(
        "Graphify's Python package is not importable. Install the pinned local tool "
        f"({EXPECTED_GRAPHIFY_VERSION}) in an isolated uv tool environment and retry."
    )


def _allowed_path(path: str) -> bool:
    p = PurePosixPath(path)
    if p.is_absolute() or ".." in p.parts or p.suffix.lower() in FORBIDDEN_SUFFIXES:
        return False
    if p.parts[0] in {"cmd", "internal"}:
        return p.suffix == ".go"
    if path in PYTHON_SOURCES:
        return True
    if p.parts[0] == "lab" and len(p.parts) == 2 and p.suffix.lower() == ".py":
        return True
    if path in LAB_DOCS:
        return True
    if path == LOCAL_SKILL:
        return True
    if path in ROOT_DOCS:
        return True
    if path == MECHANISM_INDEX_PATH:
        return True
    return (
        p.parts[0] == "docs"
        and p.suffix.lower() == ".md"
        and not path.startswith("docs/artifacts/")
        and path != REPORT_PATH
        and not p.name.endswith(".local.md")
    )


def tracked_allowlist() -> list[str]:
    roots = [
        "cmd", "internal", "scripts/research_harness.py", "scripts/test_research_harness.py",
        "scripts/graphify_project.py", "lab", LOCAL_SKILL, *sorted(ROOT_DOCS), "docs",
    ]
    tracked = subprocess.check_output(["git", "ls-files", "-s", "-z", "--", *roots], cwd=ROOT)
    untracked = subprocess.check_output(["git", "ls-files", "--others", "--exclude-standard", "-z", "--", *roots], cwd=ROOT)
    selected: list[str] = []
    total_bytes = 0
    records = [(record, True) for record in tracked.split(b"\0") if record]
    records.extend((record, False) for record in untracked.split(b"\0") if record)
    for record, is_tracked in records:
        if not record:
            continue
        if is_tracked:
            metadata, raw_path = record.split(b"\t", 1)
            mode = metadata.split(b" ", 1)[0]
            path = raw_path.decode("utf-8", errors="strict")
        else:
            mode = b"100644"
            path = record.decode("utf-8", errors="strict")
        if not _allowed_path(path):
            continue
        if mode == b"120000":
            raise SystemExit(f"Refusing to index tracked symlink: {path}")
        source = ROOT / path
        if not source.exists() and is_tracked:
            # A tracked deletion is reflected by rebuilding from the current tree.
            continue
        if source.is_symlink() or not source.is_file():
            raise SystemExit(f"Refusing non-regular or missing tracked file: {path}")
        resolved = source.resolve(strict=True)
        if not resolved.is_relative_to(ROOT):
            raise SystemExit(f"Refusing path outside repository: {path}")
        size = source.stat().st_size
        if size > MAX_FILE_BYTES:
            raise SystemExit(f"Refusing oversized corpus file ({size} bytes): {path}")
        total_bytes += size
        if total_bytes > MAX_CORPUS_BYTES:
            raise SystemExit(f"Refusing corpus larger than {MAX_CORPUS_BYTES} bytes")
        content = source.read_bytes()
        for category, pattern in SENSITIVE_PATTERNS.items():
            if pattern.search(content):
                raise SystemExit(f"Possible {category} detected in allowlisted file: {path}")
        selected.append(path)
    return sorted(set(selected))


def summarize(paths: list[str]) -> tuple[Counter[str], int]:
    counts: Counter[str] = Counter()
    total_bytes = 0
    for name in paths:
        path = ROOT / name
        counts[path.suffix.lower()] += 1
        total_bytes += path.stat().st_size
    return counts, total_bytes


def _installed_graphify_version() -> str | None:
    executable = shutil.which("graphify")
    if executable:
        try:
            result = subprocess.run([executable, "--version"], check=False, capture_output=True, text=True, timeout=5)
            match = re.search(r"\bgraphify\s+([^\s]+)", result.stdout + result.stderr, flags=re.IGNORECASE)
            if result.returncode == 0 and match:
                return match.group(1)
        except (OSError, subprocess.TimeoutExpired):
            pass
    if importlib.util.find_spec("graphify") is not None:
        try:
            return importlib.metadata.version("graphifyy")
        except importlib.metadata.PackageNotFoundError:
            pass
    return None


def _check_managed_output(out: Path) -> None:
    marker = out / ".prnl-graphify-managed"
    if out.is_symlink():
        raise SystemExit("Refusing symlinked graphify-out directory")
    if out.exists() and (not out.is_dir() or not marker.is_file()):
        raise SystemExit("graphify-out exists but is not marked as task-managed; inspect it, do not overwrite")
    if not out.exists():
        out.mkdir(mode=0o700)
        marker.write_text("PRNL Graphify local generated output\n", encoding="utf-8")
    for entry in out.iterdir():
        if entry.is_symlink():
            raise SystemExit(f"Refusing symlink in managed output: {entry.name}")
        if entry.name == "cache":
            if not entry.is_dir():
                raise SystemExit("Unexpected graphify-out/cache entry")
            for cache_entry in entry.rglob("*"):
                allowed_cache_file = cache_entry.suffix == ".json" or cache_entry.name == "last_query_stamp"
                if cache_entry.is_symlink() or (cache_entry.is_file() and not allowed_cache_file):
                    raise SystemExit(f"Unexpected file in managed Graphify cache: {cache_entry.relative_to(out)}")
        elif entry.name not in OUTPUT_FILES:
            raise SystemExit(f"Unexpected task output; refusing to overwrite: {entry.name}")


def _input_manifest(paths: list[str], graphify_version: str) -> dict[str, object]:
    files = []
    for name in paths:
        content = (ROOT / name).read_bytes()
        files.append({"path": name, "sha256": hashlib.sha256(content).hexdigest(), "size": len(content)})
    return {"schema": 1, "graphify_version": graphify_version, "files": files}


def _append_mechanism_navigation(html_path: Path) -> None:
    """Add a local, searchable status panel to Graphify's generated HTML."""
    index_path = ROOT / MECHANISM_INDEX_PATH
    try:
        index = json.loads(index_path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise SystemExit(f"Invalid mechanism navigation index ({type(exc).__name__})")
    if not isinstance(index, dict) or index.get("schema") != "prnl.mechanism-index.v1":
        raise SystemExit("Unsupported mechanism navigation index schema")
    if index.get("statuses") != ["Production", "Lab-only", "PoC", "Research-only", "Deferred"]:
        raise SystemExit("Mechanism navigation status vocabulary is incomplete or out of order")
    mechanisms = index.get("mechanisms")
    if not isinstance(mechanisms, list) or not mechanisms:
        raise SystemExit("Mechanism navigation index has no mechanisms")
    required = {"id", "name", "stage", "status", "components", "evidence", "blockers", "next_gate", "source"}
    ids: set[str] = set()
    for item in mechanisms:
        if not isinstance(item, dict) or not required <= item.keys():
            raise SystemExit("Malformed mechanism navigation entry")
        if item["status"] not in MECHANISM_STATUSES:
            raise SystemExit(f"Unknown mechanism status for {item.get('id', 'entry')}")
        if not isinstance(item["id"], str) or not re.fullmatch(r"[a-z0-9-]+", item["id"]) or item["id"] in ids:
            raise SystemExit("Mechanism IDs must be unique lowercase slugs")
        ids.add(item["id"])
        if not all(isinstance(item[key], str) for key in ("name", "stage", "evidence", "next_gate", "source")):
            raise SystemExit(f"Malformed text field in mechanism {item['id']}")
        if not all(isinstance(item[key], list) for key in ("components", "blockers")):
            raise SystemExit(f"Malformed list field in mechanism {item['id']}")
        if not all(isinstance(value, str) for key in ("components", "blockers") for value in item[key]):
            raise SystemExit(f"Malformed list item in mechanism {item['id']}")
        source_path = PurePosixPath(item["source"].split("#", 1)[0])
        if source_path.is_absolute() or ".." in source_path.parts or source_path.suffix != ".md":
            raise SystemExit(f"Mechanism source must be a local Markdown path ({item['id']})")
    payload = json.dumps(index, ensure_ascii=False, separators=(",", ":"))
    payload = payload.replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")
    fragment = r'''<style>
#prnl-mechanism-open{position:fixed;z-index:10001;right:16px;top:16px;padding:8px 12px;border:1px solid #65758b;border-radius:8px;background:#18212d;color:#f4f7fb;font:600 13px system-ui;cursor:pointer}
#prnl-mechanism-panel{display:none;position:fixed;z-index:10002;right:16px;top:58px;width:min(460px,calc(100vw - 32px));max-height:calc(100vh - 76px);overflow:auto;padding:14px;border:1px solid #65758b;border-radius:10px;background:#111923;color:#e9eef5;box-shadow:0 10px 40px #0009;font:13px/1.45 system-ui}
#prnl-mechanism-panel[data-open="true"]{display:block} #prnl-mechanism-panel h2{font-size:16px;margin:0 0 8px} #prnl-mechanism-panel p{margin:6px 0;color:#c2ccda}
#prnl-mechanism-controls{display:grid;grid-template-columns:1fr auto;gap:8px;margin:10px 0} #prnl-mechanism-controls input,#prnl-mechanism-controls select{min-width:0;padding:7px;border-radius:5px;border:1px solid #627084;background:#202b39;color:#fff}
#prnl-mechanism-list{display:grid;gap:8px} .prnl-mech-card{border:1px solid #39485b;border-left:4px solid #74839a;border-radius:6px;padding:9px;background:#18222e}
.prnl-mech-card[data-status="Production"]{border-left-color:#50c878}.prnl-mech-card[data-status="Lab-only"]{border-left-color:#56a8ff}.prnl-mech-card[data-status="PoC"]{border-left-color:#c28cff}.prnl-mech-card[data-status="Research-only"]{border-left-color:#f0bd55}.prnl-mech-card[data-status="Deferred"]{border-left-color:#ff8585}
.prnl-mech-head{display:flex;align-items:center;justify-content:space-between;gap:8px}.prnl-mech-head strong{font-size:14px}.prnl-mech-status{white-space:nowrap;border-radius:99px;padding:2px 7px;background:#293646;color:#fff;font-size:11px;font-weight:700}
.prnl-mech-card a{color:#9dccff}.prnl-mech-blocker{color:#ffd38a!important}.prnl-mech-empty{padding:12px;color:#c2ccda}
</style>
<button id="prnl-mechanism-open" type="button" aria-controls="prnl-mechanism-panel" aria-expanded="false">Mechanisms · <span id="prnl-blocker-count"></span> blockers</button>
<section id="prnl-mechanism-panel" aria-label="Connectivity mechanism inventory" data-open="false">
  <h2>Connectivity mechanism status</h2>
  <p>Navigation aid from the reviewed inventory; linked stage evidence is authoritative. Status describes implementation maturity, not universal reachability.</p>
  <div id="prnl-mechanism-controls"><input id="prnl-mechanism-search" type="search" placeholder="Search component, mechanism, or blocker" aria-label="Search mechanisms and blockers"><select id="prnl-mechanism-status" aria-label="Filter mechanism status"><option value="">All statuses</option></select></div>
  <label><input id="prnl-blockers-only" type="checkbox"> Show unresolved blockers only</label>
  <p id="prnl-mechanism-count" aria-live="polite"></p><div id="prnl-mechanism-list"></div>
</section>
<script>
(()=>{const data=__MECHANISM_INDEX__;const open=document.getElementById('prnl-mechanism-open');const panel=document.getElementById('prnl-mechanism-panel');const search=document.getElementById('prnl-mechanism-search');const status=document.getElementById('prnl-mechanism-status');const blockers=document.getElementById('prnl-blockers-only');const list=document.getElementById('prnl-mechanism-list');const count=document.getElementById('prnl-mechanism-count');const unresolved=data.mechanisms.filter(m=>m.blockers.length>0).length;document.getElementById('prnl-blocker-count').textContent=unresolved;for(const value of data.statuses){const option=document.createElement('option');option.value=value;option.textContent=value;status.append(option)}const text=(tag,value,cls)=>{const e=document.createElement(tag);e.textContent=value;if(cls)e.className=cls;return e};const render=()=>{const q=search.value.trim().toLowerCase();const visible=data.mechanisms.filter(m=>(!status.value||m.status===status.value)&&(!blockers.checked||m.blockers.length>0)&&(!q||[m.name,m.stage,m.status,...m.components,...m.blockers,m.next_gate].join(' ').toLowerCase().includes(q)));list.replaceChildren();for(const m of visible){const card=document.createElement('article');card.className='prnl-mech-card';card.dataset.status=m.status;const head=document.createElement('div');head.className='prnl-mech-head';head.append(text('strong',m.name),text('span',m.status,'prnl-mech-status'));card.append(head,text('p',m.stage+' · '+m.components.join(', ')));card.append(text('p',m.evidence));if(m.blockers.length){const b=text('p','Blocker: '+m.blockers.join(' '),'prnl-mech-blocker');card.append(b)}card.append(text('p','Next gate: '+m.next_gate));const a=document.createElement('a');a.href='../'+m.source;a.textContent='Open canonical inventory';card.append(a);list.append(card)}count.textContent=visible.length+' of '+data.mechanisms.length+' mechanisms';if(!visible.length)list.append(text('div','No matching mechanisms.','prnl-mech-empty'))};open.addEventListener('click',()=>{const shown=panel.dataset.open!=='true';panel.dataset.open=String(shown);open.setAttribute('aria-expanded',String(shown));if(shown)search.focus()});for(const control of [search,status,blockers])control.addEventListener('input',render);status.addEventListener('change',render);render()})();
</script>'''.replace("__MECHANISM_INDEX__", payload)
    html = html_path.read_text(encoding="utf-8")
    closing = html.lower().rfind("</body>")
    if closing < 0:
        raise SystemExit("Graphify HTML has no closing body tag")
    html_path.write_text(html[:closing] + fragment + "\n" + html[closing:], encoding="utf-8")


def _verify_freshness(paths: list[str]) -> tuple[str, str]:
    out = ROOT / "graphify-out"
    if not out.is_dir() or not (out / ".prnl-graphify-managed").is_file():
        return "UNAVAILABLE", "managed graph output is absent"
    graph_path = out / "graph.json"
    report_path = out / "GRAPH_REPORT.md"
    html_path = out / "graph.html"
    manifest_path = out / "input-manifest.json"
    if not graph_path.is_file() or not report_path.is_file() or not html_path.is_file() or not manifest_path.is_file():
        return "STALE", "one or more required graph artifacts are missing"
    version = _installed_graphify_version()
    if version is None:
        return "UNAVAILABLE", "Graphify CLI/package is not installed or its version cannot be read"
    try:
        current = _input_manifest(paths, version)
        saved = json.loads(manifest_path.read_text(encoding="utf-8"))
        graph = json.loads(graph_path.read_text(encoding="utf-8"))
    except Exception as exc:
        return "STALE", f"manifest or graph cannot be verified ({type(exc).__name__})"
    if saved != current:
        before = {item.get("path"): item.get("sha256") for item in saved.get("files", []) if isinstance(item, dict)}
        after = {item["path"]: item["sha256"] for item in current["files"]}
        changed = sorted(path for path in before.keys() | after.keys() if before.get(path) != after.get(path))
        return "STALE", "indexed inputs differ: " + ", ".join(changed[:8]) + (" …" if len(changed) > 8 else "")
    expected_sources = {path for path in paths if Path(path).suffix.lower() in {".go", ".py", ".md"}}
    graph_sources = {str(node.get("source_file", "")) for node in graph.get("nodes", []) if node.get("source_file")}
    if graph_sources != expected_sources:
        return "STALE", f"graph source coverage differs (expected {len(expected_sources)}, found {len(graph_sources)})"
    if any(Path(source).is_absolute() or ".." in PurePosixPath(source).parts for source in graph_sources):
        return "STALE", "graph contains a non-portable or out-of-scope source path"
    html = html_path.read_text(encoding="utf-8", errors="replace")
    if MECHANISM_INDEX_PATH in paths and (
        'id="prnl-mechanism-open"' not in html
        or 'id="prnl-mechanism-panel"' not in html
        or "prnl.mechanism-index.v1" not in html
    ):
        return "STALE", "mechanism status navigation is missing from Graphify HTML"
    graph_node_count = len(graph.get("nodes", []))
    if graph_node_count > HTML_NODE_LIMIT:
        report_text = report_path.read_text(encoding="utf-8", errors="replace")
        report_summary = re.search(
            r"(?m)^- (\d+) nodes · \d+ edges · (\d+) communities(?:\s|$)", report_text)
        html_summary = re.search(
            r'<div id="stats">(\d+) nodes &middot; \d+ edges &middot; (\d+) communities</div>', html)
        if (report_summary is None or html_summary is None
                or int(report_summary.group(1)) != graph_node_count
                or int(html_summary.group(1)) != int(report_summary.group(2))
                or int(html_summary.group(2)) != int(report_summary.group(2))):
            return "STALE", "aggregated HTML visualization does not match current graph communities"
    elif f"{graph_node_count} nodes" not in html:
        return "STALE", "HTML visualization does not match the current graph node count"
    return "CURRENT", f"{len(paths)} inputs match their working-tree SHA-256; graph sources cover the complete allowlist"


def _normalize_target_file(target: str) -> str | None:
    candidate = Path(target)
    try:
        if candidate.is_absolute():
            return candidate.resolve(strict=False).relative_to(ROOT).as_posix()
        return PurePosixPath(os.path.normpath(target)).as_posix()
    except (OSError, ValueError):
        return None


def build_graph(paths: list[str]) -> dict[str, object]:
    _maybe_reexec_with_graphify_python()
    version = _installed_graphify_version()
    if version is None:
        raise SystemExit("Graphify CLI/package is unavailable; cannot build the local graph")
    if version != EXPECTED_GRAPHIFY_VERSION:
        raise SystemExit(f"Expected Graphify {EXPECTED_GRAPHIFY_VERSION}, found {version}; review API changes before updating")

    # Limit any numerical-library thread pools before importing Graphify modules.
    for name in ("OMP_NUM_THREADS", "OPENBLAS_NUM_THREADS", "MKL_NUM_THREADS", "NUMBA_NUM_THREADS"):
        os.environ[name] = "1"
    os.environ["TOKENIZERS_PARALLELISM"] = "false"

    from graphify.analyze import god_nodes, surprising_connections
    from graphify.build import build
    from graphify.cluster import cluster, cohesion_score
    from graphify.extract import extract
    from graphify.extractors.markdown import extract_markdown
    from graphify.export import to_html, to_json
    from graphify.report import generate

    root = ROOT.resolve()
    out = ROOT / "graphify-out"
    _check_managed_output(out)
    code_paths = [ROOT / p for p in paths if Path(p).suffix.lower() in {".go", ".py"}]
    markdown_paths = [p for p in paths if Path(p).suffix.lower() == ".md"]
    started = time.monotonic()
    disk_before = shutil.disk_usage(ROOT).free

    code_result = extract(
        code_paths,
        cache_root=root,
        root=root,
        parallel=False,
        max_workers=1,
    )
    docs_result: dict[str, list[dict]] = {"nodes": [], "edges": []}
    allowed = set(paths)
    parser_errors: list[str] = []
    for relative in markdown_paths:
        parsed = extract_markdown(Path(relative))
        if parsed.get("error"):
            parser_errors.append(relative)
            continue
        docs_result["nodes"].extend(parsed.get("nodes", []))
        for edge in parsed.get("edges", []):
            target_file = edge.get("target_file")
            if target_file:
                normalized = _normalize_target_file(str(target_file))
                if normalized not in allowed:
                    continue
            docs_result["edges"].append(edge)

    if parser_errors:
        raise SystemExit("Markdown parser errors in: " + ", ".join(parser_errors))

    graph = build([code_result, docs_result], directed=False, dedup=True, dedup_llm_backend=None, root=root)
    groups = cluster(graph)
    scores = {community: cohesion_score(graph, nodes) for community, nodes in groups.items()}
    labels: dict[int, str] = {}  # No external/LLM community labeling.
    graph_file_count = len(paths)
    total_words = sum((ROOT / p).stat().st_size for p in paths) // 5
    graph_path = out / "graph.json"
    if not to_json(graph, groups, str(graph_path), force=True, community_labels=labels):
        raise SystemExit("Graphify refused to write graph.json")
    html_path = out / "graph.html"
    if not to_html(graph, groups, str(html_path), community_labels=labels or None,
                   node_limit=HTML_NODE_LIMIT):
        raise SystemExit("Graphify failed to write graph.html")
    if MECHANISM_INDEX_PATH in paths:
        _append_mechanism_navigation(html_path)
    report = generate(
        graph,
        groups,
        scores,
        labels,
        god_nodes(graph, top_n=10),
        surprising_connections(graph, groups, top_n=5),
        {"total_files": graph_file_count, "total_words": total_words},
        {"input": 0, "output": 0},
        ROOT.name,
        suggested_questions=[],
    )
    (out / "GRAPH_REPORT.md").write_text(report + "\n", encoding="utf-8")
    (out / "input-manifest.json").write_text(
        json.dumps(_input_manifest(paths, version), indent=2, sort_keys=True) + "\n",
        encoding="utf-8",
    )
    elapsed = time.monotonic() - started
    disk_after = shutil.disk_usage(ROOT).free
    return {
        "graphify_version": version,
        "files": graph_file_count,
        "code_files": len(code_paths),
        "markdown_files": len(markdown_paths),
        "nodes": graph.number_of_nodes(),
        "edges": graph.number_of_edges(),
        "communities": len(groups),
        "graph_bytes": graph_path.stat().st_size,
        "html_bytes": html_path.stat().st_size,
        "report_bytes": (out / "GRAPH_REPORT.md").stat().st_size,
        "elapsed_seconds": round(elapsed, 3),
        "disk_free_before": disk_before,
        "disk_free_after": disk_after,
        "max_rss_kib": _max_rss_kib(),
        "graph_freshness": _verify_freshness(paths)[0],
    }


def _max_rss_kib() -> int | None:
    try:
        import resource
        value = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
        return int(value if sys.platform == "darwin" else value)
    except (ImportError, OSError):
        return None


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", nargs="?", choices=("build",), default="build")
    parser.add_argument("--check", action="store_true", help="validate and summarize the tracked-file allowlist without building")
    parser.add_argument("--freshness", action="store_true", help="compare graph inputs with current tracked and eligible untracked working-tree files")
    args = parser.parse_args()
    os.chdir(ROOT)
    try:
        paths = tracked_allowlist()
    except (SystemExit, subprocess.CalledProcessError) as exc:
        if args.freshness:
            print(f"Graphify freshness: STALE (scope verification failed: {exc})")
            return 2
        raise
    counts, total_bytes = summarize(paths)
    print(f"Scope: {len(paths)} tracked or eligible untracked regular files, {total_bytes:,} bytes; " + ", ".join(f"{n} {ext}" for ext, n in sorted(counts.items())))
    print("Excluded by construction: untracked files outside the allowlist, ignored files, all symlinks, docs/artifacts, this report, credentials/runtime paths, archives, binaries, caches, venvs, and temporary data.")
    if args.freshness:
        status, explanation = _verify_freshness(paths)
        print(f"Graphify freshness: {status} ({explanation})")
        return 0 if status == "CURRENT" else 1
    if args.check:
        return 0
    result = build_graph(paths)
    print("Graphify build: " + json.dumps(result, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
