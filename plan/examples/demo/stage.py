"""Deterministic agent commands for Fleet's workflow examples."""

import hashlib
import json
import os
import socket
import sys
import time
from pathlib import Path


def summarize(inputs):
    event = inputs["event"]
    submission = {
        "pr": event["pr"],
        "commit": event["commit"],
        "nonce": event["nonce"],
        "revision": 1,
        "summary": "Evict old cache entries",
    }
    if "review" in inputs:
        previous = inputs["submission"]
        review = inputs["review"]
        findings = [inputs["code_review"]["finding"], inputs["test_review"]["finding"]]
        assert previous["pr"] == event["pr"]
        assert review["decision"] == "reject" and review["feedback"] == findings
        submission.update(
            commit=event["revised_commit"],
            revision=previous["revision"] + 1,
            summary="Keep pinned entries and add regression coverage",
            applied_review=findings,
        )
    return submission


def review(submission, kind):
    # Give both independent commands time to overlap in the demo.
    time.sleep(1.2)
    revised = submission["revision"] > 1
    if kind == "code":
        finding = "Pinned entries are skipped" if revised else "Eviction removes pinned entries"
    else:
        finding = (
            "Pinned-entry regression and existing eviction tests pass"
            if revised else "Existing age and size eviction tests pass"
        )
    passed = revised or kind == "test"
    return {
        "check": kind,
        "commit": submission["commit"],
        "revision": submission["revision"],
        "nonce": submission["nonce"],
        "finding": finding,
        "pass": passed,
        "decision": "approve" if passed else "reject",
    }


def combine(inputs):
    submission = inputs["submission"]
    code, tests = inputs["code_review"], inputs["test_review"]
    assert code["check"] == "code" and tests["check"] == "test"
    for field in ("commit", "revision", "nonce"):
        assert submission[field] == code[field] == tests[field]
    findings = [code["finding"], tests["finding"]]
    passed = code["pass"] and tests["pass"]
    result = {
        "decision": "approve" if passed else "reject",
        "feedback": findings,
        "commit": submission["commit"],
        "revision": submission["revision"],
        "nonce": submission["nonce"],
    }
    if passed:
        result["checklist"] = ["Pinned entries survive eviction", "New and existing tests pass"]
    return result


def coordinator(inputs, context):
    """One reusable agent. What it does at a stage comes from that stage's
    instructions and decision, which Fleet puts in $FLEET_WORKFLOW_CONTEXT."""
    request = inputs["request"]
    instructions = context.get("instructions", "")
    out = {"stage": context["stage"], "instructions": instructions.splitlines()[0] if instructions else ""}
    decision = context.get("decision")
    if decision:
        message = request.get("message", "").lower()
        if "unsubscribe" in message:
            choice = "archive"
        elif request.get("address") and request.get("dates"):
            choice = "book"
        else:
            choice = "clarify"
        allowed = [case["value"] for case in decision["cases"]]
        if choice not in allowed:
            raise ValueError(f"{choice} is not among {allowed}")
        target = out
        *parents, last = decision["field"].split(".")
        for key in parents:
            target = target.setdefault(key, {})
        target[last] = choice
        out["then"] = next(case["then"] for case in decision["cases"] if case["value"] == choice)
    elif "visit slots" in instructions:
        dates = request["dates"]
        out["slots"] = [dates["from"] + " 09:00", dates["to"] + " 09:00"]
        out["confirmation"] = f'Visit at {request["address"]}: {out["slots"][0]} or {out["slots"][1]}.'
    elif "missing" in instructions:
        missing = [field for field in ("address", "dates") if not request.get(field)]
        out["reply"] = f'Hi {request["from"]}, could you send the {" and ".join(missing)} for the visit?'
    return out


def execute(agent, inputs, context=None):
    if agent == "coordinator":
        return coordinator(inputs, context or {})
    if agent == "summarizer":
        return summarize(inputs)
    if agent == "code-reviewer":
        return review(inputs["submission"], "code")
    if agent == "test-reviewer":
        return review(inputs["submission"], "test")
    if agent == "review-combiner":
        return combine(inputs)
    if agent == "checksum":
        canonical = json.dumps(
            inputs["document"], ensure_ascii=False, sort_keys=True, separators=(",", ":")
        ).encode()
        return {"sha256": hashlib.sha256(canonical).hexdigest(), "canonical_bytes": len(canonical)}
    if agent == "invoice-parser":
        invoice = inputs["invoice"]
        totals = [int(row["quantity"]) * int(row["unit_cents"]) for row in invoice["items"]]
        return {"invoice_id": invoice["invoice_id"], "currency": invoice["currency"], "line_totals": totals}
    if agent == "invoice-calculator":
        invoice = inputs["normalized"]
        return {
            "invoice_id": invoice["invoice_id"],
            "currency": invoice["currency"],
            "line_count": len(invoice["line_totals"]),
            "amount_cents": sum(invoice["line_totals"]),
        }
    if agent == "receipt-writer":
        total = inputs["settlement"]
        amount = total["amount_cents"]
        receipt = (
            f'{total["invoice_id"]} | {total["currency"]} {amount // 100}.{amount % 100:02d}'
            f' | {total["line_count"]} items'
        )
        return {"receipt": receipt}
    raise ValueError(f"Unknown example agent {agent}")


def main():
    agent = sys.argv[1]
    inputs = json.loads(Path(os.environ["FLEET_WORKFLOW_INPUT"]).read_text())
    context_file = os.environ.get("FLEET_WORKFLOW_CONTEXT")
    context = json.loads(Path(context_file).read_text()) if context_file else {}
    started = time.monotonic_ns()
    out = execute(agent, inputs, context)
    out["execution"] = {
        "agent": agent, "container": socket.gethostname(),
        "started_ns": started, "finished_ns": time.monotonic_ns(),
    }
    target = Path(os.environ["FLEET_WORKFLOW_OUTPUT"])
    temporary = target.with_suffix(".publishing")
    temporary.write_text(json.dumps(out) + "\n")
    os.replace(temporary, target)


if __name__ == "__main__":
    main()
