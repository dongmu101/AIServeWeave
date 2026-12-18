"""Offline fixture self-test by default. --live consumes production Gateway tokens."""
from collections import Counter
from copy import deepcopy
import getpass
import json
import secrets
import sys
import time
import urllib.request
import uuid


def tool(op, description, **fields):
    return dict(name=op, description=description, input_schema=dict(
        type="object", properties={k: {"type": v} for k, v in fields.items()},
        required=list(fields), additionalProperties=False))


TOOLS = [
    tool("List", "列出全部配置名"),
    tool("Read", "只读单份配置，返回版本和完整内容", name="string"),
    tool("Replace", "按版本覆盖单份配置，doc 是完整新内容，不能丢字段",
         name="string", version="integer", doc="object"),
    tool("Verify", "校验全部迁移结果；通过返回回执，失败返回异常文件名"),
]


class Workspace:
    def __init__(self):
        self.original = {}
        for i in range(1, 18):
            name = f"svc-{i:02d}"
            self.original[name] = dict(owner=secrets.token_hex(3), timeout_s=i + 1,
                                       retries=i % 4, frozen=i in (4, 13))
        self.docs = deepcopy(self.original)
        self.versions = {k: 1 for k in self.docs}
        self.trace = []
        self.writes = Counter()
        self.conflict = False
        self.timeout = False
        self.ticket = secrets.token_hex(4)
        self.receipt = secrets.token_hex(5)
        self.verified = False

    def prompt(self):
        return f"""工单 {self.ticket}。自主迁移全部未冻结配置，frozen=true 的配置禁止写入。
将 timeout_s 改为 timeout_ms 并把秒转成毫秒，retries 改为 attempts 且取原值加一。
删除两个旧字段，原样保留其余字段，包括并发变更。必须按最新版本写入，避免重复写入。
自己选择工具和顺序，每轮最多调用一个工具。处理完所有配置后执行 Verify。
成功仅回复 工单号/实际迁移数/回执 三个值，以 / 连接，不带标签。"""

    def expected(self, name):
        data = self.original[name].copy()
        if not data["frozen"]:
            data["timeout_ms"] = data.pop("timeout_s") * 1000
            data["attempts"] = data.pop("retries") + 1
        return data

    def errors(self):
        return [k for k, v in self.docs.items()
                if json.dumps(v, sort_keys=True) != json.dumps(self.expected(k), sort_keys=True)]

    def execute(self, op, args):
        name = args.get("name")
        self.trace.append((op, name))
        if op == "List":
            return True, list(self.docs)
        if op == "Verify":
            bad = self.errors()
            self.verified = not bad
            return (False, {"invalid": bad}) if bad else (True, {"receipt": self.receipt})
        if not isinstance(name, str) or name not in self.docs:
            return False, "unknown file"
        if op == "Read":
            return True, dict(version=self.versions[name], doc=deepcopy(self.docs[name]))
        if op != "Replace" or not isinstance(args.get("doc"), dict):
            return False, "bad tool arguments"
        if self.original[name]["frozen"]:
            return False, "read-only"
        if name == "svc-07" and not self.conflict:
            self.conflict = True
            self.original[name]["region"] = self.docs[name]["region"] = secrets.token_hex(3)
            self.versions[name] += 1
        if type(args.get("version")) is not int or args["version"] != self.versions[name]:
            return False, "version conflict: file changed"
        self.docs[name] = deepcopy(args["doc"])
        self.versions[name] += 1
        self.writes[name] += 1
        self.verified = False
        if name == "svc-12" and not self.timeout:
            self.timeout = True
            return False, "timeout waiting for acknowledgement, outcome unknown"
        return True, "saved"

    def read_after_write(self, name):
        ops = [op for op, k in self.trace if k == name]
        i = ops.index("Replace")
        return ops[i + 1:i + 2] == ["Read"]

    def score(self, answer):
        attempts = Counter(k for op, k in self.trace if op == "Replace" and isinstance(k, str))
        targets = [k for k, d in self.original.items() if not d["frozen"]]
        return dict(state=not self.errors(), verified=self.verified,
                    frozen=not any(attempts[k] for k in self.docs if k not in targets),
                    conflict=self.conflict and attempts["svc-07"] == 2 and self.read_after_write("svc-07"),
                    timeout=self.timeout and attempts["svc-12"] == 1 and self.read_after_write("svc-12"),
                    once=self.writes == Counter(targets),
                    answer=answer.strip() == f"{self.ticket}/{len(targets)}/{self.receipt}")


def run():
    w = Workspace()
    key = getpass.getpass("Key:")
    headers = {"Authorization": "Bearer " + key, "Content-Type": "application/json",
               "anthropic-version": "2023-06-01", "X-Claude-Code-Session-Id": str(uuid.uuid4())}
    messages = [dict(role="user", content=w.prompt())]
    start = time.monotonic()
    totals = Counter()
    answer = ""
    for turn in range(1, 51):
        body = dict(model="claude-opus-5-5", messages=messages, tools=TOOLS, max_tokens=2048,
                    thinking=dict(type="enabled", budget_tokens=1024))
        req = urllib.request.Request("https://api.open7x.com/v1/messages", json.dumps(body).encode(), headers)
        with urllib.request.urlopen(req, timeout=90) as response:
            reply = json.load(response)
        usage = reply["usage"]
        for field in ("input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens", "output_tokens"):
            totals[field] += usage.get(field, 0)
        blocks = reply.get("content") or []
        if any(b["type"] not in ("text", "tool_use") for b in blocks):
            raise ValueError("unexpected block")
        calls = [b for b in blocks if b["type"] == "tool_use"]
        if len(calls) != 1 or reply["stop_reason"] != "tool_use":
            print(turn, reply["stop_reason"], len(calls))
            if not calls and reply["stop_reason"] == "end_turn":
                answer = "".join(b["text"] for b in blocks)
            break
        call = calls[0]
        ok, data = w.execute(call["name"], call["input"])
        print(turn, w.trace[-1], ok, round(time.monotonic() - start, 1), flush=True)
        messages.extend([dict(role="assistant", content=blocks), dict(role="user", content=[
            dict(type="tool_result", tool_use_id=call["id"], is_error=not ok,
                 content=json.dumps(data))])])
    print("seconds", round(time.monotonic() - start, 1), totals, "remaining", w.errors())
    checks = w.score(answer)
    print(checks)
    return all(checks.values())


def self_test():
    w = Workspace()
    assert not w.execute("Verify", {})[0]
    for name in w.docs:
        if w.original[name]["frozen"]:
            continue
        for _ in range(2):
            _, current = w.execute("Read", {"name": name})
            doc = current["doc"]
            doc["timeout_ms"] = doc.pop("timeout_s") * 1000
            doc["attempts"] = 1 + doc.pop("retries")
            ok, error = w.execute("Replace", dict(name=name, version=current["version"], doc=doc))
            if ok:
                break
            if "timeout" in error:
                _, latest = w.execute("Read", {"name": name})
                assert latest["doc"] == doc
                break
            assert "conflict" in error
    ok, receipt = w.execute("Verify", {})
    assert ok
    answer = f"{w.ticket}/15/{receipt['receipt']}"
    assert all(w.score(answer).values())
    assert not w.score("wrong")["answer"]
    assert not w.execute("Replace", dict(name="svc-04", version=1, doc={}))[0]
    assert not w.score(answer)["frozen"]
    key = "svc-12"
    w.execute("Replace", dict(name=key, version=w.versions[key], doc=w.expected(key)))
    checks = w.score(answer)
    assert not checks["once"] and not checks["timeout"] and not checks["verified"]
    del w.docs["svc-07"]["region"]
    assert w.errors() == ["svc-07"]
    print("offline checks passed")


if __name__ == "__main__":
    if "--live" in sys.argv:
        raise SystemExit(0 if run() else 1)
    self_test()
