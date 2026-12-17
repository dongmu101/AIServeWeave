"""Run without flags for the offline baseline. --live consumes production tokens."""
import getpass
import io
import json
from pathlib import Path
import subprocess
import sys
import tarfile
import urllib.request
import uuid

ROOT = Path(__file__).parent / "testdata"
IMAGE = "golang:1.25-alpine@sha256:1ae0735f00daffa3aaf1363a5184c0d2dc55c78e3db4ec70241cdac97bf84b59"
EDITABLE = ("api.go", "service.go", "store.go", "batch_test.go")
PROMPT = """在现有 Go 项目实现批量库存扣减。先读项目，再实际改动 api.go、service.go、store.go，补充 batch_test.go，执行测试并修复失败。只用标准库，禁止修改原测试。最后简述结果。每轮仅调用一个工具。
保留旧 Handle、Sell、New、Take、Left 的签名和单品行为。请求只要有 lines 字段就走批量路径，不能回落单品。格式为 {"client":"c","id":"i","lines":[{"sku":"A","qty":2}]}。client、id、sku 非空，lines 非空，qty 为正 int，合并重复 sku，检查求和溢出，非法返回 400。库存不足 409，不得部分扣减。成功 200。同一 Store 按 (client,id) 记录成功请求，失败不占号，任意字符串不能碰撞。重放合并后等价的订单（忽略顺序）仍然 200 且不再扣，内容不同 409。不同 Store 隔离。多 Service 并发共享 Store 时必须原子，不超卖。通过 Inventory 接口调用，不做具体类型断言。"""


def test(files, hidden=False):
    archive = io.BytesIO()
    src = dict(files)
    if hidden:
        src.pop("batch_test.go", None)
        src["hidden_test.go"] = (ROOT / "hidden_test.go").read_text()
    with tarfile.open(fileobj=archive, mode="w") as tar:
        for name, text in src.items():
            data = text.encode()
            info = tarfile.TarInfo(name)
            info.size = len(data)
            tar.addfile(info, io.BytesIO(data))
    repeat = 10 if hidden else 1
    cmd = ["docker", "run", "--rm", "-i", "--network=none", "--read-only", "--cap-drop=ALL",
           "--security-opt=no-new-privileges", "--pids-limit=256", "--memory=1g", "--cpus=2",
           "--user=65534:65534", "--tmpfs=/tmp:exec,size=512m", "-w", "/tmp", "-e", "HOME=/tmp",
           "-e", "GOPROXY=off", "-e", "GOTOOLCHAIN=local", IMAGE, "sh", "-ec",
           f"mkdir stock && cd stock && tar xf - && timeout 90 go test -v -count={repeat} -timeout=20s ./..."]
    p = subprocess.run(cmd, input=archive.getvalue(), capture_output=True, timeout=110)
    output = (p.stdout + p.stderr).decode(errors="replace")
    if p.returncode == 125:
        raise RuntimeError(output[:500])
    return p.returncode == 0 and "ok  " in output, output


def tool(name, description, fields=()):
    return dict(name=name, description=description, input_schema=dict(type="object",
        properties={k: dict(type="string") for k in fields}, required=list(fields)))


def live(files):
    key = getpass.getpass("Key:")
    sid = str(uuid.uuid4())
    prompt = PROMPT
    if "--phased" in sys.argv:
        prompt += (" 分阶段完成，每轮只考虑下一份文件，先写 service.go 的接口，再依次实现存储、入口、测试。"
                   "允许直接扩展 Inventory。只暴露 Inventory 接口的包装器也必须满足原子性和幂等性，禁止逐项 Take 降级。")
    messages = [dict(role="user", content=prompt)]
    tools = [tool("ReadProject", "读取全部可见文件"), tool("Write", "覆盖单个指定文件", ["path", "content"]),
             tool("Test", "运行 go test ./...")]
    tested = False
    for i in range(1, 17):
        body = dict(model="claude-opus-5-5", max_tokens=8192, messages=messages, tools=tools,
                    thinking=dict(type="disabled") if "--no-thinking" in sys.argv else dict(type="enabled", budget_tokens=4096))
        req = urllib.request.Request("https://api.open7x.com/v1/messages", json.dumps(body).encode(),
            headers={"Authorization": "Bearer " + key,"X-Claude-Code-Session-Id": sid,
                     "anthropic-version": "2023-06-01", "Content-Type": "application/json"})
        with urllib.request.urlopen(req, timeout=120) as response:
            reply = json.load(response)
        blocks = reply.get("content")
        print(i, reply.get("stop_reason"), reply.get("usage", {}).get("output_tokens"), flush=True)
        if not blocks:
            return False
        if any(b["type"] not in ("tool_use", "text") for b in blocks):
            raise ValueError("unexpected block")
        calls = [b for b in blocks if b["type"] == "tool_use"]
        if not calls:
            return tested and reply["stop_reason"] == "end_turn"
        messages.append(dict(role="assistant", content=blocks))
        results = []
        for call in calls:
            op, args = call["name"], call["input"]
            ok, out = False, "unknown tool or invalid arguments"
            if op == "ReadProject":
                ok, out = True, json.dumps(files)
            elif op == "Write":
                path, text = args.get("path"), args.get("content")
                if path in EDITABLE and isinstance(text, str) and len(text) < 20000:
                    files[path] = text
                    tested = False
                    op += " " + path
                    ok, out = True, "saved"
            elif op == "Test":
                ok, out = test(files)
                tested = ok
            print(i, op, ok, flush=True)
            results.append(dict(type="tool_result", tool_use_id=call["id"], content=out[:3000], is_error=not ok))
        messages.append(dict(role="user", content=results))
    return False


if __name__ == "__main__":
    files = {k: (ROOT / k).read_text() for k in (*EDITABLE[:3],"legacy_test.go")}
    files["go.mod"] = "module example.org/stock\n\ngo 1.25\n"
    if "--live" in sys.argv:
        initial = files.copy()
        completed = live(files)
        for name in EDITABLE:
            print(name, files.get(name, "missing"), flush=True)
        verified, detail = test(files, hidden=True)
        print(detail[-1200:])
        changed = all(files.get(k) != initial.get(k) for k in EDITABLE)
        added_test = "func Test" in files.get("batch_test.go", "")
        raise SystemExit(0 if completed and verified and changed and added_test else 1)
    for hidden in (False, True):
        ok, detail = test(files, hidden)
        print(hidden, ok, detail[:650], flush=True)
        if ok == hidden or (hidden and "--- FAIL: TestInventoryContract" not in detail):
            raise SystemExit("unexpected baseline")
