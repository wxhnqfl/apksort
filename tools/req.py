#!/usr/bin/env python3
"""开发测试用：向 apksort 的 request 接口发一条 JSON 请求。"""
import base64
import json
import subprocess
import sys

BIN = sys.argv[1]
STATE = sys.argv[2]
STORAGE = sys.argv[3]
payload = json.loads(sys.argv[4])
b64 = base64.b64encode(json.dumps(payload, ensure_ascii=False).encode()).decode()
proc = subprocess.run(
    [BIN, "--state", STATE, "--storage", STORAGE, "request", b64],
    capture_output=True, text=True,
)
print("rc:", proc.returncode)
if proc.stderr:
    print("stderr:", proc.stderr)
try:
    print(json.dumps(json.loads(proc.stdout), ensure_ascii=False, indent=2))
except Exception:
    print("stdout:", proc.stdout)