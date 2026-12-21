#!/usr/bin/env python3
"""Verify both declared and selected shared Go dependencies; no cluster access."""
import json
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
SHARED = ("github.com/getkin/kin-openapi", "k8s.io/api",
          "k8s.io/apimachinery", "k8s.io/client-go")


def selected_error(expected, module):
    name = module["Path"]
    if module.get("Replace"):
        return f"{name}: replacement overrides the shared dependency"
    if module.get("Version") != expected:
        return f"{name}: selected {module.get('Version')}, expected {expected}"
    return None


def go_json(directory, *arguments):
    output = subprocess.check_output(["go", *arguments], cwd=directory, text=True)
    decoder = json.JSONDecoder()
    while output.strip():
        value, end = decoder.raw_decode(output.lstrip())
        yield value
        output = output.lstrip()[end:]


def requirements(directory):
    manifest = next(go_json(directory, "mod", "edit", "-json"))
    return {item["Path"]: item["Version"] for item in manifest.get("Require", [])}


def main():
    expected = requirements(ROOT)
    errors = []
    for directory in [ROOT, *sorted((ROOT / "services").glob("*/go.mod"))]:
        if directory.name == "go.mod":
            directory = directory.parent
        required = requirements(directory)
        dependencies = [name for name in SHARED if name in required]
        if not dependencies:
            continue
        label = str(directory.relative_to(ROOT))
        for name in dependencies:
            if required[name] != expected[name]:
                errors.append(f"{label}: {name} requires {required[name]}, expected {expected[name]}")
        for module in go_json(directory, "list", "-mod=readonly", "-m", "-json", *dependencies):
            error = selected_error(expected[module["Path"]], module)
            if error:
                errors.append(f"{label}: {error}")
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print("PASS: shared Go requirements and selected versions match the root")
    return 0


if __name__ == "__main__":
    sys.exit(main())
