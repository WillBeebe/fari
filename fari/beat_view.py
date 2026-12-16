"""Write a private, offline Phase XI replay with just the selected clips."""

import json
import os
from pathlib import Path


def write_page(
    path: Path,
    rows: list[dict],
    seats: list[dict],
    media: dict,
    extras: list[dict] | None = None,
) -> None:
    """Extras contain the revised hearing test and then the frozen transfer run."""
    template = Path(__file__).with_suffix(".html").read_text(encoding="utf-8")
    data = {"rows": rows, "seats": seats, "media": media}
    if extras:
        data["extras"] = extras
    payload = json.dumps(
        data,
        allow_nan=False,
        default=lambda value: value.tolist(),
        separators=(",", ":"),
    ).replace("<", r"\u003c")
    with open(
        path,
        "x",
        encoding="utf-8",
        opener=lambda name, flags: os.open(name, flags, 0o600),
    ) as page:
        page.write(template.replace("__DATA__", payload))
