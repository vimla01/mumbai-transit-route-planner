"""Structured run report.

WHY this exists instead of raising on the first bad row:
a pipeline that dies on problem #1 tells you nothing about problems #2..#50,
so you fix one thing per run and iterate blindly. Instead every stage appends
its problems here, and the orchestrator fails ONCE at the end with the whole
picture. That still satisfies "missing data must fail loudly" -- it fails, it
just tells you everything first.

Severity rules:
  error()  -> the feed is wrong; the run must fail (exit non-zero).
  warn()   -> suspicious but tolerable; the feed is still usable.
  note()   -> a counted fact for the coverage report.
"""
from __future__ import annotations

import json
import logging
from collections import Counter, defaultdict
from dataclasses import dataclass, field

log = logging.getLogger("lokal.pipeline")


@dataclass
class Problem:
    stage: str
    kind: str
    detail: str


@dataclass
class RunReport:
    source_version: str = ""
    errors: list[Problem] = field(default_factory=list)
    warnings: list[Problem] = field(default_factory=list)
    # counts[stage][metric] = n -- the coverage report is built from this
    counts: dict[str, Counter] = field(default_factory=lambda: defaultdict(Counter))

    def error(self, stage: str, kind: str, detail: str) -> None:
        self.errors.append(Problem(stage, kind, detail))
        log.error("[%s] %s: %s", stage, kind, detail)

    def warn(self, stage: str, kind: str, detail: str) -> None:
        self.warnings.append(Problem(stage, kind, detail))
        log.warning("[%s] %s: %s", stage, kind, detail)

    def count(self, stage: str, metric: str, n: int = 1) -> None:
        self.counts[stage][metric] += n

    @property
    def ok(self) -> bool:
        return not self.errors

    def kind_tally(self, problems: list[Problem]) -> Counter:
        return Counter(p.kind for p in problems)

    def render(self) -> str:
        """Human-readable coverage + problem report."""
        out: list[str] = []
        out.append("=" * 72)
        out.append(f"LOKAL GTFS BUILD REPORT   source version: {self.source_version or '?'}")
        out.append("=" * 72)
        for stage in self.counts:
            out.append(f"\n[{stage}]")
            for metric, n in sorted(self.counts[stage].items()):
                out.append(f"    {metric:<44} {n:>8,}")
        if self.warnings:
            out.append(f"\n--- {len(self.warnings)} warning(s) ---")
            for kind, n in self.kind_tally(self.warnings).most_common():
                out.append(f"    {kind:<44} {n:>8,}")
            # show a sample so the tally is actionable, not just a number
            for p in self.warnings[:15]:
                out.append(f"      · [{p.stage}] {p.kind}: {p.detail}")
            if len(self.warnings) > 15:
                out.append(f"      · ... and {len(self.warnings) - 15} more")
        if self.errors:
            out.append(f"\n--- {len(self.errors)} ERROR(S) -- build failed ---")
            for kind, n in self.kind_tally(self.errors).most_common():
                out.append(f"    {kind:<44} {n:>8,}")
            for p in self.errors[:25]:
                out.append(f"      · [{p.stage}] {p.kind}: {p.detail}")
            if len(self.errors) > 25:
                out.append(f"      · ... and {len(self.errors) - 25} more")
        else:
            out.append("\nNo errors. Feed is valid by our own checks.")
        out.append("=" * 72)
        return "\n".join(out)

    def to_json(self) -> str:
        return json.dumps(
            {
                "source_version": self.source_version,
                "ok": self.ok,
                "counts": {s: dict(c) for s, c in self.counts.items()},
                "errors": [vars(p) for p in self.errors],
                "warnings": [vars(p) for p in self.warnings],
            },
            indent=1,
        )
