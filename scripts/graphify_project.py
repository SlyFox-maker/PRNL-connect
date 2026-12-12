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
    "scripts/test_graphify_project.py",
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
OUTPUT_FILES = {".prnl-graphify-managed", "graph.json", "GRAPH_REPORT.md", "graph.html", "input-manifest.json", "navigation.json"}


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


def _navigation_digest(value: dict[str, object]) -> str:
    payload = {key: item for key, item in value.items() if key != "content_sha256"}
    canonical = json.dumps(payload, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


def _community_display_labels(graph, groups: dict[int, list[str]]) -> dict[int, str]:
    """Name clusters from their actual source packages and files; retain IDs."""
    labels: dict[int, str] = {}
    for community, node_ids in groups.items():
        packages: Counter[str] = Counter()
        files: Counter[str] = Counter()
        for node_id in node_ids:
            attrs = graph.nodes[node_id]
            source = str(attrs.get("source_file", ""))
            path = PurePosixPath(source)
            if not source:
                continue
            if path.parts[0] == "internal" and len(path.parts) > 2:
                package = "/".join(path.parts[:2])
            elif path.parts[0] == "docs":
                package = "/".join(path.parts[:2]) if len(path.parts) > 2 else "docs/root"
            elif path.parts[0] in {"cmd", "lab", "scripts"}:
                package = "/".join(path.parts[:2]) if len(path.parts) > 2 else path.parts[0]
            else:
                package = "project root"
            packages[package] += 1
            files[source] += 1
        primary_packages = [name for name, _ in packages.most_common(2)] or ["unmapped source"]
        primary_files = [PurePosixPath(name).name for name, _ in files.most_common(2)]
        package_label = " + ".join(primary_packages)
        file_label = ", ".join(primary_files)
        labels[community] = f"{package_label} · {file_label} · C{community}"
    return labels


def _source_categories(source: str, file_type: str) -> list[str]:
    if not source:
        return ["Unlocated"]
    path = PurePosixPath(source)
    name = path.name.lower()
    categories: list[str] = []
    if file_type == "document" or path.suffix.lower() == ".md":
        categories.append("Documentation")
    if name.endswith("_test.go") or name.startswith("test_") or name.endswith("_test.py"):
        categories.append("Tests")
    if source.startswith("lab/") or "_lab." in name:
        categories.append("Lab")
    if "_lab." in name or "experimental" in name or "_v6_lab" in name:
        categories.append("Experimental")
    if source.startswith("scripts/"):
        categories.append("Developer tools")
    if not categories and (source.startswith("cmd/") or source.startswith("internal/")):
        categories.append("Production")
    if not categories:
        categories.append("Documentation" if path.suffix.lower() == ".md" else "Developer tools")
    return categories


def _navigation_data(graph_data: dict[str, object]) -> dict[str, object]:
    """Project Graphify's exported IDs and directed link records without rewriting them."""
    nodes: list[dict[str, object]] = []
    tree: dict[str, dict[str, object]] = {}
    for attrs in graph_data.get("nodes", []):
        node_id = str(attrs["id"])
        source = str(attrs.get("source_file", ""))
        path = PurePosixPath(source) if source else PurePosixPath("No source file")
        parts = path.parts
        root = "unlocated" if not source else (parts[0] if len(parts) > 1 else "project-root")
        subsystem_labels = {
            "internal": "Internal packages",
            "cmd": "Applications and launchers",
            "lab": "Laboratory",
            "scripts": "Developer tools",
            "docs": "Documentation",
            ".agents": "Project instructions",
            "project-root": "Project files",
            "unlocated": "Nodes without indexed source",
        }
        subsystem_id = f"subsystem:{root}"
        subsystem_label = subsystem_labels.get(root, root)
        package_name = parts[1] if len(parts) > 2 else "root"
        package_id = f"package:{root}/{package_name}"
        file_id = f"file:{source}"
        file_type = str(attrs.get("file_type", "code"))
        categories = _source_categories(source, file_type)
        item = {
            "id": str(node_id),
            "label": str(attrs.get("label", node_id)),
            "source": source,
            "location": str(attrs.get("source_location", "")),
            "file_type": file_type,
            "node_kind": str(attrs.get("node_kind", "symbol")),
            "origin": str(attrs.get("_origin", "markdown" if file_type == "document" else "ast")),
            "community": int(attrs.get("community", -1)),
            "categories": categories,
        }
        nodes.append(item)
        subsystem = tree.setdefault(subsystem_id, {"id": subsystem_id, "label": subsystem_label, "packages": {}})
        packages = subsystem["packages"]
        package = packages.setdefault(package_id, {"id": package_id, "label": package_name, "source": f"{root}/{package_name}", "files": {}})
        files = package["files"]
        file = files.setdefault(file_id, {"id": file_id, "label": path.name, "source": source, "symbols": [], "categories": set()})
        file["symbols"].append(str(node_id))
        file["categories"].update(categories)
    roots: list[dict[str, object]] = []
    for subsystem in tree.values():
        packages_out: list[dict[str, object]] = []
        for package in subsystem["packages"].values():
            files_out = []
            for file in package["files"].values():
                file["symbols"].sort()
                file["categories"] = sorted(file["categories"])
                files_out.append(file)
            package["files"] = sorted(files_out, key=lambda x: x["source"])
            packages_out.append(package)
        subsystem["packages"] = sorted(packages_out, key=lambda x: x["source"])
        roots.append(subsystem)
    roots.sort(key=lambda x: x["label"])
    edges = []
    for attrs in graph_data.get("links", []):
        edges.append({
            "source": str(attrs["source"]),
            "target": str(attrs["target"]),
            "relation": str(attrs.get("relation", "related")),
            "confidence": str(attrs.get("confidence", "UNKNOWN")),
        })
    edges.sort(key=lambda x: (x["source"], x["target"], x["relation"]))
    community_labels: dict[int, str] = {}
    for node in graph_data.get("nodes", []):
        community = int(node.get("community", -1))
        community_labels[community] = str(node.get("community_name", f"C{community}"))
    return {
        "schema": "prnl.graphify-navigation.v1",
        "hierarchy": ["Project", "Subsystem", "Package", "File", "Symbol"],
        "categories": ["Production", "Lab", "Experimental", "Tests", "Documentation", "Developer tools", "Unlocated"],
        "relation_types": sorted({edge["relation"] for edge in edges}),
        "communities": [{"id": key, "label": value} for key, value in sorted(community_labels.items())],
        "roots": roots,
        "nodes": sorted(nodes, key=lambda x: x["id"]),
        "edges": edges,
        "relationship_note": "Graphify links are extracted or inferred navigation hints; neither class proves runtime execution.",
        "impact_note": "Potential impact is a bounded reverse traversal of indexed links, not a confirmed runtime call graph.",
    }


def _append_graph_navigation(html_path: Path, navigation_path: Path) -> None:
    """Add architecture and mechanism explorers to Graphify's native graph."""
    index_path = ROOT / MECHANISM_INDEX_PATH
    try:
        index = json.loads(index_path.read_text(encoding="utf-8"))
        navigation = json.loads(navigation_path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise SystemExit(f"Invalid Graphify navigation data ({type(exc).__name__})")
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
    if not isinstance(navigation, dict) or navigation.get("schema") != "prnl.graphify-navigation.v1":
        raise SystemExit("Unsupported Graphify navigation schema")
    payload = json.dumps(navigation, ensure_ascii=False, separators=(",", ":"))
    payload = payload.replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")
    mechanism_payload = json.dumps(index, ensure_ascii=False, separators=(",", ":"))
    mechanism_payload = mechanism_payload.replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")
    fragment = r'''<style>
#prnl-explorer{position:fixed;z-index:10001;inset:0;overflow:auto;padding:20px;background:#111923;color:#e9eef5;font:14px/1.45 system-ui}
#prnl-explorer h1{font-size:21px;margin:0} #prnl-explorer h2{font-size:16px;margin:12px 0 6px} #prnl-explorer p{margin:6px 0;color:#c2ccda}
#prnl-explorer button,#prnl-explorer select,#prnl-explorer input{font:inherit;color:#eef4fb;background:#202b39;border:1px solid #627084;border-radius:6px;padding:7px}
#prnl-explorer button{cursor:pointer} #prnl-explorer button:hover{background:#2b3b50} #prnl-explorer a{color:#9dccff}
#prnl-explorer-head{display:flex;justify-content:space-between;align-items:center;gap:10px;max-width:1280px;margin:auto}
#prnl-explorer-main{max-width:1280px;margin:14px auto} #prnl-explorer-tabs{display:flex;gap:8px;border-bottom:1px solid #39485b;padding-bottom:8px}
#prnl-explorer-tabs [aria-selected="true"]{background:#315477} #prnl-architecture-view,#prnl-mechanism-view{padding-top:10px}
#prnl-nav-controls{display:grid;grid-template-columns:minmax(220px,1fr) auto auto;gap:8px;align-items:center;margin:10px 0}
#prnl-categories{display:flex;flex-wrap:wrap;gap:10px;padding:0;border:0;margin:8px 0;color:#d5deea} #prnl-categories label{white-space:nowrap}
#prnl-breadcrumbs{display:flex;gap:6px;flex-wrap:wrap;margin:10px 0} #prnl-breadcrumbs button{padding:4px 7px}
#prnl-nav-list{display:grid;grid-template-columns:repeat(auto-fill,minmax(230px,1fr));gap:8px}
.prnl-nav-card{display:block;text-align:left;padding:10px!important;background:#18222e!important;border-left:4px solid #74839a!important}
.prnl-nav-card[data-kind="subsystem"]{border-left-color:#56a8ff!important}.prnl-nav-card[data-kind="package"]{border-left-color:#50c878!important}.prnl-nav-card[data-kind="file"]{border-left-color:#f0bd55!important}.prnl-nav-card[data-kind="symbol"]{border-left-color:#c28cff!important}
.prnl-nav-card strong,.prnl-nav-card small{display:block}.prnl-nav-card small{color:#c2ccda;margin-top:4px}
#prnl-detail,#prnl-impact{margin-top:12px;border:1px solid #39485b;border-radius:8px;padding:12px;background:#18222e}
#prnl-edges{display:grid;grid-template-columns:repeat(auto-fit,minmax(300px,1fr));gap:8px}.prnl-edge{padding:8px;border:1px solid #39485b;border-radius:6px}
.prnl-warning{color:#ffd38a!important}.prnl-status-badge{display:inline-block;padding:2px 7px;border-radius:99px;background:#293646;font-weight:700}
#prnl-mechanism-list{display:grid;grid-template-columns:repeat(auto-fill,minmax(300px,1fr));gap:8px}
.prnl-mech-card{border:1px solid #39485b;border-left:4px solid #74839a;border-radius:6px;padding:9px;background:#18222e}
.prnl-mech-card[data-status="Production"]{border-left-color:#50c878}.prnl-mech-card[data-status="Lab-only"]{border-left-color:#56a8ff}.prnl-mech-card[data-status="PoC"]{border-left-color:#c28cff}.prnl-mech-card[data-status="Research-only"]{border-left-color:#f0bd55}.prnl-mech-card[data-status="Deferred"]{border-left-color:#ff8585}
.prnl-mech-head{display:flex;align-items:center;justify-content:space-between;gap:8px}.prnl-mech-head strong{font-size:14px}.prnl-mech-status{white-space:nowrap;border-radius:99px;padding:2px 7px;background:#293646;color:#fff;font-size:11px;font-weight:700}
.prnl-mech-card a{color:#9dccff}.prnl-mech-blocker{color:#ffd38a!important}.prnl-empty{padding:12px;color:#c2ccda}
</style>
<button id="prnl-return-nav" type="button" hidden>Open architecture navigation</button>
<section id="prnl-explorer" aria-label="Graphify architecture navigation">
  <div id="prnl-explorer-head"><div><h1>PRNL Architecture Explorer</h1><p>Project → Subsystem → Package → File → Symbol. Source paths define the hierarchy.</p></div><div><button id="prnl-show-original" type="button">Show original Graphify view</button> <a href="navigation.json">Download compact navigation JSON</a></div></div>
  <main id="prnl-explorer-main">
    <nav id="prnl-explorer-tabs" aria-label="Navigation views"><button data-tab="architecture" aria-selected="true">Architecture</button><button data-tab="mechanisms" aria-selected="false">Mechanism inventory</button></nav>
    <section id="prnl-architecture-view">
      <div id="prnl-nav-controls"><input id="prnl-search" type="search" placeholder="Search symbols, functions, types, files, packages" aria-label="Search graph symbols"><select id="prnl-relation-filter" aria-label="Filter relationship type"></select><select id="prnl-depth" aria-label="Neighborhood depth"><option value="1">1 hop</option><option value="2">2 hops</option></select></div>
      <fieldset id="prnl-categories"><legend>Source categories</legend></fieldset>
      <div id="prnl-breadcrumbs"></div><p id="prnl-nav-count" aria-live="polite"></p><div id="prnl-nav-list"></div><div id="prnl-detail" hidden></div><div id="prnl-impact" hidden></div>
    </section>
    <section id="prnl-mechanism-view" hidden>
      <h2>Connectivity mechanism status</h2><p>Navigation aid from the reviewed inventory; linked stage evidence is authoritative. Status indicates implementation maturity, not universal reachability.</p>
      <div id="prnl-mechanism-controls"><input id="prnl-mechanism-search" type="search" placeholder="Search component, mechanism, or blocker" aria-label="Search mechanisms and blockers"><select id="prnl-mechanism-status" aria-label="Filter mechanism status"><option value="">All statuses</option></select></div>
      <label><input id="prnl-blockers-only" type="checkbox"> Show unresolved blockers only</label><p id="prnl-mechanism-count" aria-live="polite"></p><div id="prnl-mechanism-list"></div>
    </section>
  </main>
</section>
<button id="prnl-mechanism-open" type="button" hidden>Mechanisms · <span id="prnl-blocker-count"></span> blockers</button>
<script>
(()=>{
const nav=__NAV_DATA__, inventory=__MECHANISM_INDEX__;
const byId=new Map(nav.nodes.map(n=>[n.id,n]));
const communityNames=new Map(nav.communities.map(c=>[c.id,c.label]));
const linksBySource=new Map(), linksByTarget=new Map();
for(const e of nav.edges){(linksBySource.get(e.source)||linksBySource.set(e.source,[]).get(e.source)).push(e);(linksByTarget.get(e.target)||linksByTarget.set(e.target,[]).get(e.target)).push(e)}
const $=id=>document.getElementById(id), label=(tag,value,cls)=>{const e=document.createElement(tag);e.textContent=value;if(cls)e.className=cls;return e};
const explorer=$('prnl-explorer'), returnNav=$('prnl-return-nav'), roots=nav.roots;
let path=[], selectedNode=null, activeTab='architecture';
const categoryChecks=[];
for(const category of nav.categories){const wrap=document.createElement('label'), input=document.createElement('input');input.type='checkbox';input.checked=true;input.value=category;input.addEventListener('change',renderTree);wrap.append(input,document.createTextNode(' '+category));$('prnl-categories').append(wrap);categoryChecks.push(input)}
const selectedCategories=()=>new Set(categoryChecks.filter(x=>x.checked).map(x=>x.value));
const relation=$('prnl-relation-filter');relation.append(new Option('All relationship types',''));for(const r of nav.relation_types)relation.append(new Option(r,r));
const relationAllowed=e=>!relation.value||e.relation===relation.value;
function fileHasCategory(file,cats){return file.symbols.some(id=>{const n=byId.get(id);return n&&n.categories.some(c=>cats.has(c))})}
function filteredItems(items,level){const cats=selectedCategories();return items.filter(item=>{if(level==='subsystem')return Object.values(item.packages).some(p=>Object.values(p.files).some(f=>fileHasCategory(f,cats)));if(level==='package')return Object.values(item.files).some(f=>fileHasCategory(f,cats));if(level==='file')return fileHasCategory(item,cats);if(level==='symbol')return item.categories.some(c=>cats.has(c));return true})}
function currentItems(){if(path.length===0)return filteredItems(roots,'subsystem');if(path.length===1)return filteredItems(path[0].packages,'package');if(path.length===2)return filteredItems(path[1].files,'file');if(path.length===3)return filteredItems(path[2].symbols.map(id=>byId.get(id)).filter(Boolean),'symbol');return []}
function setPathToNode(n){for(const root of roots){for(const pkg of root.packages){const file=pkg.files.find(f=>f.source===n.source);if(file){path=[root,pkg,file];selectedNode=n;activeTab='architecture';showTab();renderTree();renderDetails(n);return}}}}
function makeCard(item,kind,subtitle,onClick){const b=label('button','',`prnl-nav-card`);b.type='button';b.dataset.kind=kind;b.append(label('strong',item.label));if(subtitle)b.append(label('small',subtitle));b.addEventListener('click',onClick);return b}
function renderTree(){const list=$('prnl-nav-list'),crumb=$('prnl-breadcrumbs'),search=$('prnl-search').value.trim().toLowerCase();list.replaceChildren();crumb.replaceChildren();const levels=['Project','Subsystem','Package','File','Symbol'];crumb.append(label('span',levels[0]));for(let i=0;i<path.length;i++){const b=label('button',path[i].label);b.addEventListener('click',()=>{path=path.slice(0,i);selectedNode=null;$('prnl-detail').hidden=true;$('prnl-impact').hidden=true;renderTree()});crumb.append(document.createTextNode(' / '),b)}
if(search){const cats=selectedCategories();const hits=nav.nodes.filter(n=>n.categories.some(c=>cats.has(c))&&(`${n.label} ${n.source} ${n.node_kind} ${n.id}`.toLowerCase().includes(search)));const score=n=>{const l=n.label.toLowerCase(),s=n.source.toLowerCase(),base=s.split('/').pop()||s,id=n.id.toLowerCase();return l===search?100:l.startsWith(search)?90:l.includes(search)?80:base===search?70:base.includes(search)?60:s.includes(search)?50:id.includes(search)?40:0};hits.sort((a,b)=>score(b)-score(a)||a.source.localeCompare(b.source)||a.label.localeCompare(b.label));const shown=hits.slice(0,120);$('prnl-nav-count').textContent=`${hits.length} matches (showing ${shown.length}, ranked by exact name/path match)`;for(const n of shown){const c=communityNames.get(n.community)||`C${n.community}`;list.append(makeCard(n,'symbol',`${n.node_kind} · ${n.source}:${n.location} · ${c}`,()=>setPathToNode(n)))}if(!hits.length)list.append(label('p','No matches.','prnl-empty'));return}
const level=path.length===0?'subsystem':path.length===1?'package':path.length===2?'file':'symbol';let items=currentItems();$('prnl-nav-count').textContent=`${items.length} ${level}s`;
const plural=(n,w)=>`${n} ${w}${n===1?'':'s'}`;
for(const item of items){if(level==='subsystem'){const count=item.packages.reduce((n,p)=>n+p.files.length,0);list.append(makeCard(item,level,`${plural(item.packages.length,'package')} · ${plural(count,'file')}`,()=>{path=[item];renderTree()}))}else if(level==='package'){list.append(makeCard(item,level,`${plural(item.files.length,'file')} · ${item.source}`,()=>{path.push(item);renderTree()}))}else if(level==='file'){const count=item.symbols.filter(id=>{const n=byId.get(id);return n&&n.categories.some(c=>selectedCategories().has(c))}).length;list.append(makeCard(item,level,`${plural(count,'symbol')} · ${item.source} · ${item.categories.join(', ')}`,()=>{path.push(item);renderTree()}))}else{const community=communityNames.get(item.community)||`C${item.community}`;list.append(makeCard(item,level,`${item.node_kind} · ${item.source}:${item.location} · ${community}`,()=>{selectedNode=item;renderDetails(item)}))}}
if(!items.length)list.append(label('p','No items match the selected categories.','prnl-empty'))}
function edgeCard(e,direction){const other=byId.get(direction==='incoming'?e.source:e.target);const row=document.createElement('div');row.className='prnl-edge';row.append(label('strong',`${e.relation} · ${e.confidence}`),label('p',`${direction==='incoming'?'from':'to'} ${other?other.label:e[direction==='incoming'?'source':'target']}`));if(e.confidence==='INFERRED')row.append(label('p','Inferred relationship; not a confirmed function call.','prnl-warning'));if(other){const b=label('button','Open node');b.addEventListener('click',()=>setPathToNode(other));row.append(b)}return row}
function renderDetails(n){const box=$('prnl-detail');box.hidden=false;box.replaceChildren();box.append(label('h2',n.label),label('p',`${n.node_kind} · ${n.origin} · ${n.source||'no indexed source'}:${n.location}`),label('p',`Categories: ${n.categories.join(', ')} · Community: ${communityNames.get(n.community)||'unknown'}`));if(n.source){const a=label('a','Open source file');a.href='../'+n.source;box.append(a)}else box.append(label('p','This graph node has no indexed source file.'));box.append(label('p',nav.relationship_note,'prnl-warning'));const rows=document.createElement('div');rows.id='prnl-edges';const incoming=(linksByTarget.get(n.id)||[]).filter(relationAllowed).slice(0,30),outgoing=(linksBySource.get(n.id)||[]).filter(relationAllowed).slice(0,30);box.append(label('h2',`Direct dependencies: ${incoming.length} incoming · ${outgoing.length} outgoing`));for(const e of incoming)rows.append(edgeCard(e,'incoming'));for(const e of outgoing)rows.append(edgeCard(e,'outgoing'));box.append(rows);const impact=label('button','Show potential impact (bounded reverse traversal)');impact.addEventListener('click',()=>renderImpact(n));box.append(impact);const neighborhood=label('button','Show bounded neighborhood');neighborhood.addEventListener('click',()=>renderNeighborhood(n));box.append(neighborhood)}
function traverse(start,direction,maxDepth){const visited=new Set([start.id]), result=[];let frontier=[start.id];for(let d=0;d<maxDepth;d++){const next=[];for(const id of frontier){const edges=(direction==='incoming'?linksByTarget.get(id):linksBySource.get(id))||[];for(const e of edges.filter(relationAllowed)){const id2=direction==='incoming'?e.source:e.target;if(visited.has(id2))continue;visited.add(id2);next.push(id2);result.push({edge:e,id:id2,depth:d+1})}}frontier=next}return result}
function renderImpact(n){const box=$('prnl-impact');box.hidden=false;box.replaceChildren(label('h2',`Potential impact from ${n.label}`),label('p',nav.impact_note,'prnl-warning'));const hits=traverse(n,'incoming',Number($('prnl-depth').value));for(const hit of hits.slice(0,100)){const x=byId.get(hit.id);box.append(label('p',`${hit.depth} hop · ${hit.edge.relation} · ${hit.edge.confidence} · ${x?x.label:hit.id} · ${x?x.source:''}`))}if(!hits.length)box.append(label('p','No incoming path for the selected relation/depth.'))}
function renderNeighborhood(n){const box=$('prnl-impact');box.hidden=false;box.replaceChildren(label('h2',`Bounded neighborhood around ${n.label}`),label('p',nav.relationship_note,'prnl-warning'));const a=traverse(n,'incoming',Number($('prnl-depth').value)),b=traverse(n,'outgoing',Number($('prnl-depth').value));for(const h of [...a,...b].slice(0,100)){const x=byId.get(h.id);box.append(label('p',`${h.depth} hop · ${h.edge.relation} · ${h.edge.confidence} · ${x?x.label:h.id} · ${x?x.source:''}`))}}
function showTab(){const isArch=activeTab==='architecture';$('prnl-architecture-view').hidden=!isArch;$('prnl-mechanism-view').hidden=isArch;for(const b of document.querySelectorAll('#prnl-explorer-tabs button'))b.setAttribute('aria-selected',String(b.dataset.tab===activeTab))}
for(const b of document.querySelectorAll('#prnl-explorer-tabs button'))b.addEventListener('click',()=>{activeTab=b.dataset.tab;showTab()});
const mSearch=$('prnl-mechanism-search'),mStatus=$('prnl-mechanism-status'),mBlockers=$('prnl-blockers-only'),mList=$('prnl-mechanism-list'),mCount=$('prnl-mechanism-count');for(const s of inventory.statuses)mStatus.append(new Option(s,s));$('prnl-blocker-count').textContent=inventory.mechanisms.filter(m=>m.blockers.length).length;
function renderMechanisms(){const q=mSearch.value.trim().toLowerCase(),items=inventory.mechanisms.filter(m=>(!mStatus.value||m.status===mStatus.value)&&(!mBlockers.checked||m.blockers.length)&&(!q||[m.name,m.stage,m.status,...m.components,...m.blockers,m.next_gate].join(' ').toLowerCase().includes(q)));mList.replaceChildren();for(const m of items){const card=document.createElement('article');card.className='prnl-mech-card';card.dataset.status=m.status;const head=document.createElement('div');head.className='prnl-mech-head';head.append(label('strong',m.name),label('span',m.status,'prnl-mech-status'));card.append(head,label('p',`${m.stage} · ${m.components.join(', ')}`),label('p',m.evidence));if(m.blockers.length)card.append(label('p','Blocker: '+m.blockers.join(' '),'prnl-mech-blocker'));card.append(label('p','Next gate: '+m.next_gate));const a=label('a','Open canonical inventory');a.href='../'+m.source;card.append(a);mList.append(card)}mCount.textContent=`${items.length} of ${inventory.mechanisms.length} mechanisms`;if(!items.length)mList.append(label('p','No matching mechanisms.','prnl-empty'))}
$('prnl-search').addEventListener('input',renderTree);for(const c of categoryChecks)c.addEventListener('change',renderTree);relation.addEventListener('change',()=>selectedNode&&renderDetails(selectedNode));$('prnl-depth').addEventListener('change',()=>{});mSearch.addEventListener('input',renderMechanisms);mStatus.addEventListener('change',renderMechanisms);mBlockers.addEventListener('change',renderMechanisms);
$('prnl-show-original').addEventListener('click',()=>{explorer.hidden=true;returnNav.hidden=false});returnNav.addEventListener('click',()=>{explorer.hidden=false;returnNav.hidden=true});
renderTree();renderMechanisms();showTab();
})();
</script>'''.replace("__NAV_DATA__", payload).replace("__MECHANISM_INDEX__", mechanism_payload)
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
    navigation_path = out / "navigation.json"
    if not graph_path.is_file() or not report_path.is_file() or not html_path.is_file() or not manifest_path.is_file() or not navigation_path.is_file():
        return "STALE", "one or more required graph artifacts are missing"
    version = _installed_graphify_version()
    if version is None:
        return "UNAVAILABLE", "Graphify CLI/package is not installed or its version cannot be read"
    try:
        current = _input_manifest(paths, version)
        saved = json.loads(manifest_path.read_text(encoding="utf-8"))
        graph = json.loads(graph_path.read_text(encoding="utf-8"))
        navigation = json.loads(navigation_path.read_text(encoding="utf-8"))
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
    if (navigation.get("schema") != "prnl.graphify-navigation.v1"
            or navigation.get("source_graph_sha256") != hashlib.sha256(graph_path.read_bytes()).hexdigest()
            or navigation.get("content_sha256") != _navigation_digest(navigation)):
        return "STALE", "compact navigation index does not match graph.json"
    html = html_path.read_text(encoding="utf-8", errors="replace")
    if MECHANISM_INDEX_PATH in paths and (
        'id="prnl-explorer"' not in html
        or 'id="prnl-architecture-view"' not in html
        or 'id="prnl-mechanism-view"' not in html
        or "prnl.mechanism-index.v1" not in html
        or "prnl.graphify-navigation.v1" not in html
        or str(navigation.get("content_sha256", "")) not in html
    ):
        return "STALE", "architecture or mechanism navigation is missing from Graphify HTML"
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
    labels = _community_display_labels(graph, groups)
    graph_file_count = len(paths)
    total_words = sum((ROOT / p).stat().st_size for p in paths) // 5
    graph_path = out / "graph.json"
    if not to_json(graph, groups, str(graph_path), force=True, community_labels=labels):
        raise SystemExit("Graphify refused to write graph.json")
    navigation_path = out / "navigation.json"
    navigation_data = _navigation_data(json.loads(graph_path.read_text(encoding="utf-8")))
    navigation_data["source_graph_sha256"] = hashlib.sha256(graph_path.read_bytes()).hexdigest()
    navigation_data["content_sha256"] = _navigation_digest(navigation_data)
    navigation_path.write_text(json.dumps(navigation_data, ensure_ascii=False, separators=(",", ":")) + "\n", encoding="utf-8")
    html_path = out / "graph.html"
    if not to_html(graph, groups, str(html_path), community_labels=labels or None,
                   node_limit=HTML_NODE_LIMIT):
        raise SystemExit("Graphify failed to write graph.html")
    if MECHANISM_INDEX_PATH in paths:
        _append_graph_navigation(html_path, navigation_path)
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
