"""Focused tests for the local Graphify navigation projection."""

from __future__ import annotations

import unittest

from scripts import graphify_project as graphify


class _NodeView:
    def __init__(self, values: dict[str, dict[str, object]]) -> None:
        self.values = values

    def __call__(self, data: bool = False):
        if data:
            return self.values.items()
        return self.values.keys()

    def __getitem__(self, key: str) -> dict[str, object]:
        return self.values[key]


class _Graph:
    def __init__(self) -> None:
        self.nodes = _NodeView({
            "function:session": {
                "label": "startSession",
                "source_file": "internal/node/session.go",
                "source_location": "12",
                "file_type": "code",
                "node_kind": "function",
                "_origin": "ast",
                "community": 7,
            },
            "document:agents": {
                "label": "Pornaul Development Guide",
                "source_file": "AGENTS.md",
                "source_location": "1",
                "file_type": "document",
                "node_kind": "section",
                "_origin": "markdown",
                "community": 8,
            },
            "function:lab": {
                "label": "startLabSession",
                "source_file": "internal/invite/interactive_v6_lab.go",
                "source_location": "20",
                "file_type": "code",
                "node_kind": "function",
                "_origin": "ast",
                "community": 9,
            },
            "type:peer-id": {
                "label": "peer.ID",
                "source_file": "",
                "source_location": "",
                "file_type": "code",
                "node_kind": "type",
                "_origin": "ast",
                "community": 10,
            },
        })
        self._edges = [
            ("function:session", "function:lab", {
                "relation": "calls",
                "confidence": "EXTRACTED",
            }),
        ]

    def edges(self, data: bool = False):
        if data:
            return self._edges
        return [(source, target) for source, target, _ in self._edges]


class GraphifyNavigationTests(unittest.TestCase):
    def exported_graph(self):
        graph = _Graph()
        labels = graphify._community_display_labels(
            graph, {7: ["function:session"], 8: ["document:agents"], 9: ["function:lab"], 10: ["type:peer-id"]}
        )
        return {
            "nodes": [
                {"id": node_id, **attrs, "community_name": labels[int(attrs["community"])]}
                for node_id, attrs in graph.nodes(data=True)
            ],
            # Keep this directed order deliberately; Graphify's clustering graph is undirected.
            "links": [{
                "source": "function:session",
                "target": "function:lab",
                "relation": "calls",
                "confidence": "EXTRACTED",
            }],
        }

    def test_projection_preserves_graph_ids_and_edge_metadata(self) -> None:
        graph_data = self.exported_graph()
        nav = graphify._navigation_data(graph_data)

        self.assertEqual({node["id"] for node in nav["nodes"]}, {node["id"] for node in graph_data["nodes"]})
        self.assertEqual(nav["edges"], [{
            "source": "function:session",
            "target": "function:lab",
            "relation": "calls",
            "confidence": "EXTRACTED",
        }])
        self.assertIn("internal/node", graph_data["nodes"][0]["community_name"])
        self.assertIn("session.go", graph_data["nodes"][0]["community_name"])
        self.assertIn("C7", graph_data["nodes"][0]["community_name"])

    def test_hierarchy_categories_and_root_files(self) -> None:
        nav = graphify._navigation_data(self.exported_graph())
        roots = {root["id"]: root for root in nav["roots"]}

        project_files = roots["subsystem:project-root"]["packages"][0]["files"]
        self.assertEqual(project_files[0]["source"], "AGENTS.md")
        unlocated = roots["subsystem:unlocated"]["packages"][0]["files"][0]
        self.assertEqual(unlocated["label"], "No source file")
        unlocated_node = next(node for node in nav["nodes"] if node["id"] == "type:peer-id")
        self.assertEqual(unlocated_node["categories"], ["Unlocated"])
        internal_packages = roots["subsystem:internal"]["packages"]
        lab_node = next(node for node in nav["nodes"] if node["id"] == "function:lab")
        self.assertEqual(lab_node["categories"], ["Lab", "Experimental"])
        self.assertIn("Production", {category for node in nav["nodes"] for category in node["categories"]})
        self.assertIn("Tests", nav["categories"])
        self.assertIn("Unlocated", nav["categories"])
        self.assertEqual({package["label"] for package in internal_packages}, {"node", "invite"})

    def test_navigation_digest_covers_content_and_excludes_its_digest_field(self) -> None:
        value = {"schema": "prnl.graphify-navigation.v1", "nodes": ["a"]}
        first = graphify._navigation_digest(value)
        value["content_sha256"] = first
        self.assertEqual(graphify._navigation_digest(value), first)
        value["nodes"].append("b")
        self.assertNotEqual(graphify._navigation_digest(value), first)


if __name__ == "__main__":
    unittest.main()
