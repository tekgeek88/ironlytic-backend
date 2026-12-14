#!/usr/bin/env python3
"""Exercise the deployed staging API using isolated synthetic accounts only."""
import concurrent.futures
import http.cookiejar
import json
import secrets
import urllib.error
import urllib.request
import uuid

BASE = "https://api.staging.ironlytic.com/api/v1"
SLUG = "dumbbell-bench-press"


class Client:
    def __init__(self):
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))
        self.password = secrets.token_urlsafe(24)
        self.call("POST", "/auth/register", {
            "email": f"duplicate-regression-{uuid.uuid4()}@example.test",
            "password": self.password, "displayName": "Duplicate regression fixture",
        }, 201)

    def call(self, method, path, body=None, expected=200):
        request = urllib.request.Request(BASE + path, method=method,
            data=None if body is None else json.dumps(body).encode(),
            headers={"Content-Type": "application/json"})
        try:
            response = self.opener.open(request, timeout=30)
        except urllib.error.HTTPError as error:
            response = error
        raw = response.read()
        assert response.code == expected, f"{method} {path}: {response.code} != {expected}: {raw[:500]!r}"
        return json.loads(raw) if raw else None

    def close(self):
        self.call("DELETE", "/account", {"confirmation": "SOFT_DELETE", "password": self.password}, 204)


def main():
    clients = []
    checks = []
    try:
        owner = Client()
        clients.append(owner)
        other = Client()
        clients.append(other)
        canonical = owner.call("GET", f"/exercises/{SLUG}")
        assert canonical["scope"] == "shared" and canonical["loadLabel"] == "lb per hand"
        for name in ["Dumbbell Bench Press", "  DUMBBELL--BENCH...PRESS  "]:
            owner.call("POST", "/exercises", {"name": name, "categoryId": "chest", "trackingType": "weight_reps"}, 409)
        variation = owner.call("POST", "/exercises", {"name": "Dumbbell Bench Press Paused Regression", "categoryId": "chest", "trackingType": "weight_reps"})
        other.call("GET", "/exercises/" + variation["slug"], expected=404)
        owner.call("PATCH", "/exercises/" + variation["slug"], {"name": "Dumbbell Bench Press"}, 409)
        checks.append("shared normalized duplicates blocked; distinct variation allowed; rename and cross-account isolation enforced")

        def race(_):
            body = {"name": "Concurrent regression lift", "categoryId": "chest", "trackingType": "weight_reps"}
            req = urllib.request.Request(BASE + "/exercises", method="POST", data=json.dumps(body).encode(), headers={"Content-Type": "application/json"})
            owner.jar.add_cookie_header(req)
            try:
                with urllib.request.urlopen(req, timeout=30) as res:
                    return res.code
            except urllib.error.HTTPError as error:
                return error.code
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
            statuses = sorted(pool.map(race, range(4)))
        assert statuses == [200, 409, 409, 409], statuses
        checks.append("four concurrent creates yield exactly one exercise")

        for day, weight, reps in [(5, 15, 12), (11, 20, 18)]:
            path = "/workouts/" + str(uuid.uuid4())
            owner.call("PUT", path, {"title": "Consolidation regression", "startedAt": f"2026-12-{day:02d}T18:00:00Z", "timeZone": "America/Los_Angeles"})
            owner.call("PUT", path + "/exercises/" + SLUG, {})
            for kind, load, count in [("warmup", 40, 3), ("normal", weight, reps)]:
                owner.call("PUT", path + "/exercises/" + SLUG + "/sets/" + str(uuid.uuid4()), {
                    "kind": kind, "weightLb": load, "reps": count, "note": "Preserve regression note", "effort": "just_right",
                })
            owner.call("PUT", path + "/finish", {"endedAt": f"2026-12-{day:02d}T18:30:00Z"})
        history = owner.call("GET", f"/exercises/{SLUG}/history")
        assert [(p["day"], p["weightLb"], p["reps"]) for p in history["points"]] == [("2026-12-05", 15, 12), ("2026-12-11", 20, 18)]
        rid = str(uuid.uuid4())
        owner.call("PUT", "/routines/" + rid, {"name": "New routine regression", "exercises": [{"slug": SLUG, "targets": [{"kind": "warmup", "weightLb": 5, "reps": 5}, {"reps": 10}, {"weightLb": 17.5, "reps": 10}]}]})
        current = "/workouts/" + str(uuid.uuid4())
        owner.call("PUT", current, {"routineId": rid, "startedAt": "2026-12-13T18:00:00Z"})
        detail = owner.call("GET", current)
        targets = detail["exercises"][0]["targets"]
        assert targets[0]["weightLb"] == 5 and targets[2]["weightLb"] == 17.5
        previous = owner.call("GET", current + f"/exercises/{SLUG}/previous-sets")
        assert previous["lastWorkingWeightLbBySide"]["unspecified"] == 20
        checks.append("15-to-20 per-hand chart history; latest working default 20; heavier warmups excluded; explicit plans preserved")
        owner.call("PUT", current + f"/exercises/{SLUG}/sets/" + str(uuid.uuid4()), {"targetId": targets[1]["id"], "kind": "normal", "weightLb": 20, "reps": 10, "effort": "hard", "note": "Active workout still works"})
        exported = owner.call("GET", "/account/export")
        receiver = Client()
        clients.append(receiver)
        conflicting = json.loads(json.dumps(exported))
        conflicting["exercises"][0]["name"] = "DUMBBELL--BENCH PRESS"
        rejected_preview = receiver.call("POST", "/account/import/preview", conflicting)
        assert rejected_preview["conflicts"], rejected_preview
        receiver.call("POST", "/account/import", conflicting, 409)
        assert receiver.call("GET", "/workouts") == []
        checks.append("legacy backup duplication is reported and rejected atomically without importing partial history")
        preview = receiver.call("POST", "/account/import/preview", exported)
        assert not preview["conflicts"], preview
        result = receiver.call("POST", "/account/import", exported)
        assert not result["conflicts"], result
        repeat = receiver.call("POST", "/account/import", exported)
        assert not repeat["conflicts"] and repeat["added"]["sets"] == 0, repeat
        restored = receiver.call("GET", "/account/export")
        assert len(restored["sets"]) == len(exported["sets"])
        for field in ["note", "effort", "weight_lb", "reps", "kind"]:
            assert sorted(str(s.get(field)) for s in restored["sets"]) == sorted(str(s.get(field)) for s in exported["sets"]), field
        restored_history = receiver.call("GET", f"/exercises/{SLUG}/history")
        assert [(p["day"], p["weightLb"], p["reps"]) for p in restored_history["points"]] == [("2026-12-05", 15, 12), ("2026-12-11", 20, 18)]
        checks.append("active target logging; export/import/repeat import; canonical shared history preserved")
        print(json.dumps({"status": "passed", "checks": checks}, indent=2))
    finally:
        for client in clients:
            client.close()


if __name__ == "__main__":
    main()
