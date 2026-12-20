#!/usr/bin/env python3
"""Print a JUnit XML file (svst-cli --junit) as a Markdown table, e.g. for a CI job summary."""
import sys
import xml.etree.ElementTree as ET


def main(path: str) -> None:
    root = ET.parse(path).getroot()
    print(f"### Scenarios: {root.get('tests')} run, {root.get('failures')} failed, {root.get('errors')} errors\n")
    print("| Scenario | Result | Time |")
    print("|---|---|---|")
    for case in root.iter("testcase"):
        if case.find("failure") is not None:
            result = "❌ failed: " + (case.find("failure").get("message") or "")
        elif case.find("error") is not None:
            result = "⚠️ error: " + (case.find("error").get("message") or "")
        else:
            result = "✅ passed"
        result = result.replace("|", "\\|")
        print(f"| {case.get('name')} | {result} | {case.get('time')} s |")


if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else "bin/reports/junit.xml")
