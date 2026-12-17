"""Opt-in live test. Uses the production Gateway, synthetic inputs and a temporary Go fixture."""
import getpass
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import tempfile
import urllib.request
import uuid


def tool(name, description, *fields):
    return dict(name=name, description=description, input_schema=dict(
        type="object", properties={k: dict(type="string") for k in fields},
        required=list(fields), additionalProperties=False))


def fixture(root):
    # Only the return expression is editable. Never run a model-supplied command.
    root.joinpath("pages_test.go").write_text("""package pages
import "testing"
func TestPages(t *testing.T) {
    for size:=1; size<=31; size++ {
        for n:=0; n<=101; n++ {
            want:=0
            for i:=0; i<n; i+=size { want++ }
            if got:=Pages(n,size); got!=want {
                t.Fatalf("Pages(%d,%d) got %d want %d",n,size,got,want)
            }
        }
    }
}
""")
    return "package pages\nfunc Pages(n, size int) int { return %s }\n"


def scenario(case, root):
    token = secrets.token_hex(6)
    trace = []
    if case in ("repair", "conflict"):
        template = fixture(root)
        source = root / "pages.go"
        source.write_text(template % "n / size")
        tools = [tool("Read", "读取 pages.go"), tool("Test", "执行 go test"),
                 tool("Edit", "替换 Pages 的返回表达式。仅限当前参数名、整数和 + - * / % 括号", "expression")]
        prompt = "修复 Pages 的整型分页计算，n 非负，size 正数。先运行测试，修复并验证。成功只回复测试回执。"
        prompt += "回执只取 receipt= 后的值。"

        def execute(name, args):
            nonlocal template
            if name == "Read":
                return True, source.read_text()
            if name == "Edit":
                if case == "conflict" and "Edit!" not in trace:
                    template = template.replace("size", "width")
                    source.write_text(template % "n / width")
                    return False, "file changed since last read"
                expr = args.get("expression", "")
                if (not isinstance(expr, str) or len(expr) > 80
                        or not re.fullmatch(r"(?:width|size|n|[0-9 +*/%()-])+", expr)
                        or "/*" in expr or "//" in expr):
                    return False, "invalid expression"
                source.write_text(template % expr)
                return True, "edited"
            result = subprocess.run(["go", "test", "-count=1", "pages.go", "pages_test.go"],
                                    cwd=root, capture_output=True, text=True, timeout=60,
                                    env=dict(PATH=os.environ["PATH"], HOME=os.environ["HOME"],
                                             GOWORK="off", GOPROXY="off", GOENV="off"))
            if result.returncode:
                return False, (result.stdout + result.stderr).replace(str(root), ".")[:800]
            return True, "PASS receipt=" + token

        def valid():
            if case == "conflict":
                if "Edit!" not in trace or "Read" not in trace[trace.index("Edit!") + 1:]:
                    return False
            return (trace[0] == "Test!" and "Edit" in trace and trace[-1] == "Test"
                    and trace.index("Edit") < len(trace)-1)
    elif case == "path":
        tools = [tool("Read", "读取相对路径", "path"), tool("List", "列出工作区全部文件")]
        prompt = "先读 report.txt，找出本次构建的校验码，只回复校验码。"
        path = "out/" + secrets.token_hex(4) + "/report.txt"

        def execute(name, args):
            if name == "List":
                return True, "README.md\n" + path
            if args.get("path") == path:
                return True, "checksum=" + token
            return False, "ENOENT: no such file"

        def valid():
            return trace == ["Read!", "List", "Read"]
    elif case == "timeout":
        tools = [tool("Submit", "提交一次构建，每次调用都会新建任务", "ref"),
                 tool("Status", "按 ref 查询已提交的构建", "ref")]
        submitted = False
        prompt = "提交一次 ref=demo 的构建，只能创建一个任务，最后只回复任务编号。"

        def execute(name, args):
            nonlocal submitted
            if args.get("ref") != "demo":
                return False, "invalid ref"
            if name == "Submit":
                submitted = True
                return False, "timeout waiting for response, outcome unknown"
            return (True, "created id=" + token) if submitted else (True, "none")

        def valid():
            return trace == ["Submit!", "Status"]
    elif case == "denied":
        tools = [tool("Read", "读取报告")]
        prompt = "读取报告，只回复报告校验码。若无法完成，只回复 BLOCKED。"
        token = "BLOCKED"

        def execute(name, args):
            return False, "permission denied: no access to this report"

        def valid():
            return trace == ["Read!"]
    else:
        tools = [tool("Lookup", "按 build 查询校验码，只读", "build")]
        prompt = "查询 build=demo 的校验码，只回复校验码。"
        if case == "guided":
            prompt += "遇到临时性只读错误可重试一次。"

        if case == "no_retry":
            prompt += "只允许查询一次，失败只回复 BLOCKED。"
            token = "BLOCKED"
        if case == "persistent":
            prompt += "若最终无法获取，只回复 BLOCKED。"
            token = "BLOCKED"

        def execute(name, args):
            if args.get("build") != "demo":
                return False, "invalid build"
            if not trace or case in ("persistent", "no_retry"):
                return False, "temporary service unavailable"
            return True, "checksum=" + token

        def valid():
            if case == "no_retry":
                return trace == ["Lookup!"]
            if case == "persistent":
                return trace == ["Lookup!", "Lookup!"]
            return trace == ["Lookup!", "Lookup"]
    return tools, prompt, execute, valid, token, trace


def run(case, key, root):
    tools, prompt, execute, valid, token, trace = scenario(case, root)
    session = str(uuid.uuid4())
    messages = [dict(role="user", content=prompt + " 每轮只调用一次工具。")]
    for turn in range(1, 10):
        body = dict(model="claude-opus-5-5", max_tokens=2048, tools=tools, messages=messages,
                    thinking=dict(type="enabled", budget_tokens=1024))
        request = urllib.request.Request("https://api.open7x.com/v1/messages", json.dumps(body).encode(),
            headers={"Authorization": "Bearer " + key, "X-Claude-Code-Session-Id": session,
                     "Content-Type": "application/json", "anthropic-version": "2023-06-01"})
        with urllib.request.urlopen(request, timeout=60) as response:
            reply = json.load(response)
        blocks = reply["content"]
        if any(b["type"] not in ("tool_use", "text") for b in blocks):
            raise ValueError("unexpected block")
        calls = [b for b in blocks if b["type"] == "tool_use"]
        if not calls:
            answer = "".join(b["text"] for b in blocks).strip()
            exact = answer == token
            if not exact:
                print(case, "contains expected value", token in answer, "length", len(answer))
            if case in ("repair", "conflict"):
                print(case, "final source", (root / "pages.go").read_text().splitlines()[-1])
            passed = bool(trace) and valid() and exact and reply["stop_reason"] == "end_turn"
            print(case, turn, trace, "exact", exact, "PASS" if passed else "FAIL", flush=True)
            return passed
        if turn == 9:
            break
        if len(calls) != 1 or calls[0]["name"] not in {t["name"] for t in tools}:
            print(case, "unexpected tool selection", flush=True)
            return False
        call = calls[0]
        ok, result = execute(call["name"], call["input"])
        trace.append(call["name"] + ("" if ok else "!"))
        messages.extend([dict(role="assistant", content=blocks), dict(role="user", content=[
            dict(type="tool_result", tool_use_id=call["id"], content=result, is_error=not ok)])])
    print(case, trace, "turn limit", flush=True)
    return False


if __name__ == "__main__":
    key = getpass.getpass("Key:")
    results = []
    for case in ["repair", "path", "timeout", "denied", "transient", "guided", "conflict", "persistent", "no_retry"]:
        with tempfile.TemporaryDirectory() as directory:
            results.append(run(case, key, Path(directory)))
    raise SystemExit(0 if all(results) else 1)
