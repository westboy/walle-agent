#!/usr/bin/env python3
"""walle 静态主页的基础完整性检查，不参与页面运行。"""

from __future__ import annotations

import json
import shutil
import subprocess
from html.parser import HTMLParser
from pathlib import Path

ROOT = Path(__file__).resolve().parent


class PageCollector(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self.ids: list[str] = []
        self.local_refs: list[str] = []
        self.images_without_alt = 0

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        values = dict(attrs)
        if values.get("id"):
            self.ids.append(values["id"] or "")
        for key in ("href", "src"):
            value = values.get(key)
            if value and value.startswith("./"):
                self.local_refs.append(value)
        if tag == "img" and "alt" not in values:
            self.images_without_alt += 1


def main() -> int:
    errors: list[str] = []
    html = (ROOT / "index.html").read_text(encoding="utf-8")
    css = (ROOT / "styles.css").read_text(encoding="utf-8")

    collector = PageCollector()
    collector.feed(html)

    duplicate_ids = sorted({item for item in collector.ids if collector.ids.count(item) > 1})
    if duplicate_ids:
        errors.append(f"duplicate ids: {duplicate_ids}")

    missing_refs = [ref for ref in collector.local_refs if not (ROOT / ref).exists()]
    if missing_refs:
        errors.append(f"missing local refs: {missing_refs}")

    if collector.images_without_alt:
        errors.append(f"images without alt: {collector.images_without_alt}")

    if css.count("{") != css.count("}"):
        errors.append("unbalanced css braces")

    node = shutil.which("node")
    if node:
        result = subprocess.run(
            [node, "--check", str(ROOT / "script.js")],
            capture_output=True,
            text=True,
            check=False,
        )
        if result.returncode != 0:
            errors.append(f"node --check failed: {result.stderr.strip()}")

    report = {
        "ids": len(collector.ids),
        "local_refs": len(collector.local_refs),
        "images_without_alt": collector.images_without_alt,
        "css_braces": [css.count("{"), css.count("}")],
        "node_check": bool(node),
        "errors": errors,
    }
    print(json.dumps(report, ensure_ascii=False, indent=2))
    return 1 if errors else 0


if __name__ == "__main__":
    raise SystemExit(main())
