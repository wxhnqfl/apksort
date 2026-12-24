#!/usr/bin/env python3
"""全功能集成测试：直接运行编译好的 apksort 二进制，覆盖所有命令与边界场景。

用法：python3 tools/integration_test.py [二进制路径] [真实样本目录]
真实样本目录（默认 /tmp/apkfix）需包含 helloworld.apk、scene.apk、sortify.zip；
缺少时自动跳过依赖真实 APK 的用例（其余用例继续）。
"""
import base64
import hashlib
import json
import os
import shutil
import signal
import stat
import subprocess
import sys
import time
import zipfile

BIN = os.path.abspath(sys.argv[1] if len(sys.argv) > 1 else "/tmp/apksort-test")
SAMPLES = sys.argv[2] if len(sys.argv) > 2 else "/tmp/apkfix"
ROOT = "/tmp/apksort-e2e"
STATE = f"{ROOT}/state"
SD = f"{ROOT}/sdcard"
DL = f"{SD}/Download"
MOD = f"{ROOT}/module"
FAILS = []
SKIPS = []
DAEMON = None
PROP = os.path.join(os.path.dirname(__file__), "..", "module", "module.prop")
VERSION = next(line.split("=", 1)[1].strip() for line in open(PROP) if line.startswith("version="))


def check(cond, msg):
    print(("  ok   " if cond else "  FAIL ") + msg)
    if not cond:
        FAILS.append(msg)


def section(title):
    print(f"\n== {title} ==")


def req(payload, binary=None):
    b64 = base64.b64encode(json.dumps(payload, ensure_ascii=False).encode()).decode()
    p = subprocess.run([binary or BIN, "--state", STATE, "--storage", SD, "--module", MOD, "request", b64],
                       capture_output=True, text=True, timeout=60)
    if not p.stdout.strip():
        raise RuntimeError(f"no output, rc={p.returncode}, stderr={p.stderr}")
    return json.loads(p.stdout)


def ok(payload):
    r = req(payload)
    if not r.get("ok"):
        raise RuntimeError(f"request failed: {payload} -> {r}")
    return r.get("data")


def raw_request(text, binary=None):
    p = subprocess.run([binary or BIN, "--state", STATE, "--storage", SD, "--module", MOD, "request", text],
                       capture_output=True, text=True, timeout=30)
    return json.loads(p.stdout)


def make_mod_zip(path, name=None, version=None, mid="m1", vcode="1", author="tester", extra=None):
    lines = []
    if mid is not None:
        lines.append(f"id={mid}")
    if name is not None:
        lines.append(f"name={name}")
    if version is not None:
        lines.append(f"version={version}")
    if vcode is not None:
        lines.append(f"versionCode={vcode}")
    if author is not None:
        lines.append(f"author={author}")
    if extra:
        lines.extend(extra)
    with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("module.prop", "\n".join(lines) + "\n")
        z.writestr("service.sh", "#!/system/bin/sh\n")


def names(d):
    return sorted(os.listdir(d)) if os.path.isdir(d) else []


def sha(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def stop_daemon():
    global DAEMON
    if DAEMON is not None and DAEMON.poll() is None:
        DAEMON.terminate()
        try:
            DAEMON.wait(timeout=5)
        except Exception:
            DAEMON.kill()
    DAEMON = None


def start_daemon():
    global DAEMON
    DAEMON = subprocess.Popen([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "daemon"],
                              stdout=open(f"{ROOT}/service.log", "w"), stderr=subprocess.STDOUT)


def wait_for(pred, timeout=12, step=0.2):
    deadline = time.time() + timeout
    while time.time() < deadline:
        if pred():
            return True
        time.sleep(step)
    return pred()


def reset_env():
    stop_daemon()
    shutil.rmtree(ROOT, ignore_errors=True)
    os.makedirs(STATE)
    os.makedirs(DL)
    os.makedirs(MOD)


def wait_daemon_ready():
    return wait_for(lambda: ok({"command": "snapshot"})["serviceRunning"], timeout=5)


HAVE_REAL = all(os.path.exists(f"{SAMPLES}/{n}") for n in ("helloworld.apk", "scene.apk", "sortify.zip"))
if not HAVE_REAL:
    SKIPS.append("真实 APK/模块样本缺失，跳过依赖样本的用例")

# ---------------------------------------------------------------- CLI 基础
section("1. CLI：version / init / 未知命令 / 缺参数")
reset_env()
p = subprocess.run([BIN, "version"], capture_output=True, text=True)
check(p.returncode == 0 and p.stdout.strip() == f"apksort {VERSION}", f"version 输出：{p.stdout.strip()}")
p = subprocess.run([BIN], capture_output=True, text=True)
check(p.returncode == 2 and "用法" in p.stderr, "无参数打印用法并退出 2")
p = subprocess.run([BIN, "bogus"], capture_output=True, text=True)
check(p.returncode == 2 and "未知命令" in p.stderr, "未知命令退出 2")
p = subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], capture_output=True, text=True)
check(p.returncode == 0 and os.path.exists(f"{STATE}/config.json") and os.path.exists(f"{STATE}/history.json"), "init 生成 config.json 与 history.json")
check(stat.S_IMODE(os.stat(STATE).st_mode) == 0o700, f"状态目录权限 700（实际 {oct(stat.S_IMODE(os.stat(STATE).st_mode))}）")
check(stat.S_IMODE(os.stat(f"{STATE}/config.json").st_mode) == 0o600, "config.json 权限 600")
# 第二次 init 不覆盖已有设置
cfg0 = json.load(open(f"{STATE}/config.json"))
cfg0["settleSeconds"] = 7
json.dump(cfg0, open(f"{STATE}/config.json", "w"), ensure_ascii=False)
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
check(json.load(open(f"{STATE}/config.json"))["settleSeconds"] == 7, "重复 init 保留已有设置")
subprocess.run([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "request", "!!!"], capture_output=True)
check(raw_request("!!!")["ok"] is False, "非法 base64 返回 ok=false")
check(raw_request(base64.b64encode(b"{bad").decode())["ok"] is False, "非法 JSON 返回 ok=false")
p = subprocess.run([BIN, "--state", STATE, "--storage", SD, "request"], capture_output=True, text=True)
check(json.loads(p.stdout)["ok"] is False, "request 缺内容返回 ok=false")

# ---------------------------------------------------------------- 配置接口
section("2. snapshot / settings.save 与配置校验")
snap = ok({"command": "snapshot"})
check(snap["version"] == VERSION and snap["serviceRunning"] is False and snap["last"] is None, "初始 snapshot 符合预期")
check(snap["history"] == [] and snap["holds"] == [], "初始 history/holds 为空数组")
cfg = snap["settings"]
check(cfg["source"] == f"{SD}/Download" and cfg["apkDest"] == f"{SD}/Download/APK" and cfg["moduleDest"] == f"{SD}/Download/模块", "默认路径基于 --storage")
check(cfg["settleSeconds"] == 7, "snapshot 读取到磁盘上的当前配置")

def save_cfg(**kw):
    c = dict(cfg)
    c.update(kw)
    return req({"command": "settings.save", "settings": c})

for name, kw in [
    ("间隔 2 秒", {"intervalSeconds": 2}), ("间隔 86401 秒", {"intervalSeconds": 86401}),
    ("等待 -1 秒", {"settleSeconds": -1}), ("等待 86401 秒", {"settleSeconds": 86401}),
    ("相对源路径", {"source": "Download"}), ("源含 ..", {"source": f"{SD}/Download/../x"}),
    ("根目录", {"source": "/"}), ("系统目录 /system", {"apkDest": "/system/app"}),
    ("系统目录 /data", {"moduleDest": "/data/local/tmp"}),
    ("APK 目标等于源", {"apkDest": cfg["source"]}), ("模块目标等于源", {"moduleDest": cfg["source"]}),
    ("源在目标内", {"source": f"{SD}/A/B", "apkDest": f"{SD}/A"}),
    ("模板为空", {"apkTemplate": " "}), ("模板含 /", {"apkTemplate": "{name}/x"}),
    ("模板含 ..", {"apkTemplate": "{name}..x"}), ("模板无稳定变量", {"apkTemplate": "{version}"}),
    ("非法 schema", {"schema": 5}),
]:
    r = save_cfg(**kw)
    check(r["ok"] is False, f"拒绝非法配置：{name}（{r.get('error', '')[:40]}）")
check(req({"command": "settings.save"})["ok"] is False, "缺 settings 字段返回错误")
check(req({"command": "nope"})["ok"] is False, "未知 command 返回错误")
good = {"autoSort": False, "intervalSeconds": 3, "settleSeconds": 2, "source": f"{DL}/",
        "apkDest": f"{SD}//Download/APK/", "apkTemplate": "{name}_v{version}",
        "moduleDest": f"{SD}/Download/模块", "moduleTemplate": "{name}_{version}"}
r = save_cfg(**good)
check(r["ok"] is True and r["data"]["source"] == DL and r["data"]["apkDest"] == f"{SD}/Download/APK", "合法配置保存并规范化路径")
check(r["data"]["autoSort"] is False, "autoSort=false 保存成功")
cfg = r["data"]
# 关闭 APK 整理时，其路径可为空且不校验
r = save_cfg(apkEnabled=False, apkDest="")
check(r["ok"] is True and r["data"]["apkDest"] == "", "关闭 APK 整理后跳过其路径校验")
check(save_cfg(apkEnabled=True, apkDest=f"{SD}/Download/APK")["ok"] is True, "重新开启 APK 整理并保存")
# 还原源路径（之前测试把 source 填错会失败，这里重新取一次）
cfg = ok({"command": "snapshot"})["settings"]

# ---------------------------------------------------------------- 预览 & 整理
section("3. preview / run：APK、模块 zip、坏包、普通 zip、隐藏/临时/符号链接/子目录")
if HAVE_REAL:
    shutil.copy(f"{SAMPLES}/helloworld.apk", DL)
    shutil.copy(f"{SAMPLES}/scene.apk", DL)
    shutil.copy(f"{SAMPLES}/sortify.zip", DL)
    shutil.copy(f"{SAMPLES}/helloworld.apk", f"{DL}/UPPER.APK")
    open(f"{DL}/坏包.apk", "wb").write(b"not an apk")
    make_mod_zip(f"{DL}/普通包.zip", mid=None, name=None, version=None)  # 没有 module.prop 字段也算内容为空 → 应报错而非当普通 zip
    with zipfile.ZipFile(f"{DL}/普通包.zip", "w") as z:
        z.writestr("readme.txt", "hi")
    open(f"{DL}/.隐藏.apk", "wb").write(b"hidden")
    open(f"{DL}/下载中.apk.part", "wb").write(b"part")
    os.makedirs(f"{DL}/子目录", exist_ok=True)
    shutil.copy(f"{SAMPLES}/helloworld.apk", f"{DL}/子目录/内部.apk")
    os.symlink(f"{SAMPLES}/helloworld.apk", f"{DL}/链接.apk")
    # 目标里预置同名不同内容，验证预览冲突编号
    os.makedirs(f"{DL}/APK", exist_ok=True)
    open(f"{DL}/APK/HelloWorld_v1.0.apk", "wb").write(b"old different content")

    snap_before = ok({"command": "snapshot"})
    pv = ok({"command": "preview"})
    s = pv["summary"]
    check(s["candidates"] == 5 and s["moved"] == 4 and s["failed"] == 1, f"预览统计：{s}")
    by_name = {i["fileName"]: i for i in pv["items"]}
    # 目录按文件名升序扫描：UPPER.APK 在前，先拿 (2)；helloworld.apk 随后拿 (3)
    check(by_name["helloworld.apk"]["newName"] == "HelloWorld_v1.0 (3).apk", f"冲突预览编号：{by_name['helloworld.apk']['newName']}")
    check(by_name["UPPER.APK"]["newName"] == "HelloWorld_v1.0 (2).apk", f"大写扩展名处理：{by_name['UPPER.APK']['newName']}")
    check(by_name["sortify.zip"]["newName"] == "Sortify_5.0.zip" and by_name["sortify.zip"]["type"] == "module", "模块 zip 预览名称")
    check("APK 解析失败" in by_name["坏包.apk"]["reason"], f"坏包原因带详情：{by_name['坏包.apk']['reason']}")
    check("普通包.zip" not in by_name and "链接.apk" not in by_name and ".隐藏.apk" not in by_name, "普通 zip/符号链接/隐藏文件不进结果")
    check(not os.path.exists(f"{DL}/模块") and not os.path.exists(f"{DL}/APK/质感文件_v1.7.5.apk"), "预览不改动任何文件")
    check(ok({"command": "snapshot"})["history"] == [], "预览不写历史")

    r = ok({"command": "run"})
    s = r["summary"]
    check(r["saved"] is True and s["moved"] == 4 and s["failed"] == 1, f"手动整理结果：saved={r['saved']} {s}")
    check(names(f"{DL}/APK") == sorted(["HelloWorld_v1.0 (2).apk", "HelloWorld_v1.0 (3).apk", "HelloWorld_v1.0.apk", "Scene_vN1 2026.11.apk"]), f"APK 目录：{names(f'{DL}/APK')}")
    check(names(f"{DL}/模块") == ["Sortify_5.0.zip"], f"模块目录：{names(f'{DL}/模块')}")
    check(os.path.exists(f"{DL}/坏包.apk") and os.path.exists(f"{DL}/普通包.zip") and os.path.exists(f"{DL}/子目录/内部.apk") and os.path.islink(f"{DL}/链接.apk"), "不该动的文件都保留原位")
    hist = ok({"command": "snapshot"})["history"]
    check(len(hist) == 1 and hist[0]["trigger"] == "manual" and hist[0]["summary"]["moved"] == 4, "历史记录 1 条 manual 且统计正确")
    check(len(hist[0]["items"]) == 5 and any(i["status"] == "error" for i in hist[0]["items"]), "历史详情含 4 个已整理 + 1 个失败")
    last = ok({"command": "snapshot"})["last"]
    check(last and last["trigger"] == "manual" and last["summary"]["moved"] == 4 and len(last["items"]) == 5, "last.json 更新为手动结果")

    # 再跑一次：没有新文件，不新增历史
    r2 = ok({"command": "run"})
    check(r2["saved"] is False and r2["summary"]["moved"] == 0 and r2["summary"]["failed"] == 1, "重复整理不移动、不写历史")
    check(len(ok({"command": "snapshot"})["history"]) == 1, "历史仍为 1 条")
else:
    print("  skip（缺少真实样本）")

# ---------------------------------------------------------------- 去重
section("4. 重复文件：默认加序号 / 开启自动去重删副本 / 撤销跳过去重记录")
if HAVE_REAL:
    # 新下载一份与目标里已经整理好的完全一样的内容 → 默认不去重，产生 (2)
    shutil.copy(f"{SAMPLES}/sortify.zip", f"{DL}/sortify.zip")
    r = ok({"command": "run"})
    check(r["summary"]["moved"] == 1 and r["summary"]["deduped"] == 0, f"关闭去重时同名同内容仍移动：{r['summary']}")
    check("Sortify_5.0 (2).zip" in names(f"{DL}/模块"), f"生成序号文件：{names(f'{DL}/模块')}")
    # 清理这次产生的副本并撤销这次记录，避免干扰后续
    os.remove(f"{DL}/模块/Sortify_5.0 (2).zip")
    # 开启去重
    cfg = ok({"command": "snapshot"})["settings"]
    check(save_cfg(dedupe=True)["ok"] is True, "开启 dedupe")
    target = f"{DL}/模块/Sortify_5.0.zip"
    h_before = sha(target)
    shutil.copy(f"{SAMPLES}/sortify.zip", f"{DL}/sortify.zip")
    r = ok({"command": "run"})
    check(r["summary"]["deduped"] == 1 and r["summary"]["moved"] == 0, f"开启去重后删副本：{r['summary']}")
    check(not os.path.exists(f"{DL}/sortify.zip") and sha(target) == h_before, "源副本被删、目标未变")
    hist = ok({"command": "snapshot"})["history"]
    check(len(hist) == 3 and hist[0]["items"][0]["status"] == "dedupe", "去重写入历史")
    check(hist[0]["trigger"] == "manual" and hist[0]["summary"]["deduped"] == 1, "去重历史统计正确")
    # 手动整理目录再放一份：dedupe 命中但内容不同 → 正常移动加序号
    shutil.copy(f"{SAMPLES}/helloworld.apk", f"{DL}/helloworld.apk")
    # 同名同内容发生在第一个候选：HelloWorld_v1.0.apk 已存在且内容就是 helloworld.apk → dedupe
    r = ok({"command": "run"})
    check(r["summary"]["deduped"] == 1 and not os.path.exists(f"{DL}/helloworld.apk"), f"同内容 APK 去重：{r['summary']}")
    check(save_cfg(dedupe=False)["ok"] is True, "关闭 dedupe")

# ---------------------------------------------------------------- 撤销 + 撤销保护
section("5. undo / 撤销保护 holds")
snap = ok({"command": "snapshot"})
check(len(snap["holds"]) == 0, "此时还没有撤销保护")
# 手动整理产生新记录：放入一个模块 zip
make_mod_zip(f"{DL}/撤销测试.zip", name="撤销模块", version="1.2", mid="undo1")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1 and os.path.exists(f"{DL}/模块/撤销模块_1.2.zip"), "准备撤销样本已移动")
res = ok({"command": "undo"})["result"]
check(res["restored"] == 1 and res["conflicted"] == 0, f"撤销恢复 1 个：{res}")
check(os.path.exists(f"{DL}/撤销测试.zip") and not os.path.exists(f"{DL}/模块/撤销模块_1.2.zip"), "文件按原路径原名放回")
snap = ok({"command": "snapshot"})
check(len(snap["holds"]) == 1 and snap["holds"][0]["path"] == f"{DL}/撤销测试.zip", f"撤销后写入保护：{snap['holds']}")
check(snap["history"][0]["undone"] is True and snap["history"][0]["undoRestored"] == 1, "历史标记已撤销及恢复数")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 0 and os.path.exists(f"{DL}/撤销测试.zip"), "受保护文件不会被再次整理")
# holds.release 空参数不能误清空
bad = req({"command": "holds.release"})
check(bad["ok"] is False and len(ok({"command": "snapshot"})["holds"]) == 1, "holds.release 缺路径报错且不清空保护")
# 单个放行
out = ok({"command": "holds.release", "path": f"{DL}/撤销测试.zip"})["holds"]
check(out == [] and ok({"command": "snapshot"})["holds"] == [], "单个放行成功")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1 and os.path.exists(f"{DL}/模块/撤销模块_1.2.zip"), "放行后可正常整理")
# 撤销后文件内容变化（重新下载）→ 自动解除保护
res = ok({"command": "undo"})["result"]
check(res["restored"] == 1, "再次撤销成功")
make_mod_zip(f"{DL}/撤销测试.zip", name="撤销模块", version="1.3", mid="undo1")
os.utime(f"{DL}/撤销测试.zip", (time.time() + 5, time.time() + 5))
pv = ok({"command": "preview"})
moved_names = [i["fileName"] for i in pv["items"] if i["status"] == "plan"]
check("撤销测试.zip" in moved_names, f"重新下载后进入预览可整理：{moved_names}")
check(len(ok({"command": "snapshot"})["holds"]) == 1, "预览只读，不提前改写 holds.json")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1 and os.path.exists(f"{DL}/模块/撤销模块_1.3.zip"), "解除保护后整理为新版本")
check(ok({"command": "snapshot"})["holds"] == [], "整理后变化文件的保护记录被清理")
# 连续两次撤销：第二次应继续撤销更早一次未撤销的记录
h = ok({"command": "snapshot"})["history"]
undone_flags = [x["undone"] for x in h]
check(undone_flags.count(False) >= 1, "历史中仍有未撤销记录")
res2 = ok({"command": "undo"})["result"]
check(res2["restored"] >= 1, f"连续撤销命中更早记录（恢复 {res2['restored']} 个）")
# 释放全部保护
ok({"command": "holds.release", "all": True})
check(ok({"command": "snapshot"})["holds"] == [], "全部放行后 holds 为空")
# 再撤销直到没有可撤销记录（被手动删掉目标文件的旧记录会返回警告，不再恢复任何文件）
for _ in range(20):
    r = req({"command": "undo"})
    if not r["ok"]:
        check("没有可以撤销" in r["error"], f"无可撤销时给出明确提示：{r['error']}")
        break
    if r["data"]["result"]["restored"] == 0:
        check(bool(r["data"].get("warning")), f"无法恢复的旧记录返回警告且不标已撤销：{r['data'].get('warning', '')[:40]}")
        break
    ok({"command": "holds.release", "all": True})

# ---------------------------------------------------------------- 撤销失败场景
section("6. 撤销异常：目标丢失/原位置被占/目标是文件夹")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False, intervalSeconds=3, settleSeconds=2)})
make_mod_zip(f"{DL}/a.zip", name="模块A", version="1", mid="ma")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1, "已移动模块A")
# 目标被删除 → 冲突，不标已撤销
os.remove(f"{DL}/模块/模块A_1.zip")
w = req({"command": "undo"})
check(w["ok"] is True and w["data"].get("warning") and w["data"]["result"]["restored"] == 0 and w["data"]["result"]["conflicted"] == 1,
      f"目标丢失：返回警告且恢复 0：{w['data']['result']} / {w['data'].get('warning')}")
check(ok({"command": "snapshot"})["history"][0]["undone"] is False, "全部冲突时不把历史标成已撤销（可重试）")
# 把目标文件放回、源位置占用 → 冲突
make_mod_zip(f"{DL}/tmp_src.zip", name="模块A", version="1", mid="ma")
shutil.move(f"{DL}/tmp_src.zip", f"{DL}/模块/模块A_1.zip")
open(f"{DL}/a.zip", "wb").write(b"blocker")
w = req({"command": "undo"})
check(w["ok"] is True and w["data"].get("warning") and w["data"]["result"]["conflicted"] == 1, f"原位置被占：冲突（{w['data'].get('warning')}）")
# 移除占用后重试成功
os.remove(f"{DL}/a.zip")
res = ok({"command": "undo"})["result"]
check(res["restored"] == 1 and os.path.exists(f"{DL}/a.zip"), "排除冲突后重试撤销成功")
ok({"command": "holds.release", "all": True})
# 目标是文件夹 → 不能把文件夹搬回下载目录
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1, "再次移动模块A")
dest_file = f"{DL}/模块/模块A_1.zip"
os.remove(dest_file)
os.makedirs(dest_file)
w = req({"command": "undo"})
check(w["ok"] is True and w["data"].get("warning") and w["data"]["result"]["conflicted"] == 1, f"目标是文件夹时算冲突（{w['data'].get('warning')}）")
check(os.path.isdir(dest_file) and not os.path.exists(f"{DL}/a.zip"), "文件夹没有被搬回下载目录")
os.rmdir(dest_file)
w = req({"command": "undo"})
check(w["ok"] is True and w["data"].get("warning") and w["data"]["result"]["conflicted"] == 1, "目录移除但目标文件不在时仍算冲突")
# 把目标文件放回后再撤销成功
make_mod_zip(f"{DL}/tmp_src2.zip", name="模块A", version="1", mid="ma")
shutil.move(f"{DL}/tmp_src2.zip", dest_file)
res = ok({"command": "undo"})["result"]
check(res["restored"] == 1 and os.path.exists(f"{DL}/a.zip"), "目标恢复为文件后可撤销")

# ---------------------------------------------------------------- 命名边界（模块 zip）
section("7. 命名模板与边界")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False, intervalSeconds=3, settleSeconds=2)})
make_mod_zip(f"{DL}/v.zip", name="工具_v", version="", mid="vv", vcode="")
r = ok({"command": "run"})
check(r["items"][0]["newName"] == "工具_v.zip", f"名字自带 _v 且版本为空不被误删：{r['items'][0]['newName']}")
make_mod_zip(f"{DL}/special.zip", name='测试/模块:名称*?"<>|', version="2.0 beta", mid="sp", author="张三")
r = ok({"command": "run"})
newname = r["items"][0]["newName"]
check(newname == "测试_模块_名称_______2.0 beta.zip", f"非法字符替换与空格折叠：{newname}")
check(os.path.exists(f"{DL}/模块/{newname}"), "含非法字符的模块成功落盘")
long_name = "超长模块名" * 30
make_mod_zip(f"{DL}/long.zip", name=long_name, version="1.0", mid="lg")
r = ok({"command": "run"})
newname = r["items"][0]["newName"]
check(len(newname.encode()) <= 255 and newname.endswith(".zip") and len(newname.replace(".zip", "")) <= 90, f"超长中文名被截断到合法长度：{len(newname.encode())} 字节 / {len(newname)-4} 字符")
check(os.path.exists(f"{DL}/模块/{newname}"), "超长名文件成功创建")
# 自定义模板：{id}_{code}_{author}_{original}
cfg = ok({"command": "snapshot"})["settings"]
r = save_cfg(moduleTemplate="{id}_{code}_{author}_{original}")
check(r["ok"] is True, "自定义模块模板保存成功")
make_mod_zip(f"{DL}/custom.zip", name="随便", version="9", mid="cid", vcode="77", author="作者甲")
r = ok({"command": "run"})
check(any(i["newName"] == "cid_77_作者甲_custom.zip" for i in r["items"] if i["status"] == "moved"), f"全部变量替换：{[i.get('newName') for i in r['items']]}")
# 保存含 {version} 前缀的模板 + 版本为空的模块
r = save_cfg(moduleTemplate="{name}-v{version}")
make_mod_zip(f"{DL}/nover.zip", name="无版本", version="", mid="nv", vcode="")
r = ok({"command": "run"})
check(any(i["newName"] == "无版本.zip" for i in r["items"] if i["status"] == "moved"), f"模板 name-vversion 版本为空 → 无版本.zip：{[i.get('newName') for i in r['items']]}")
# 损坏的 zip 名为 .zip → 报错，不动
open(f"{DL}/坏模块.zip", "wb").write(b"not a zip")
pv = ok({"command": "preview"})
bad = [i for i in pv["items"] if i["fileName"] == "坏模块.zip"]
check(bad and bad[0]["status"] == "error" and "zip 无法打开" in bad[0]["reason"], f"损坏 zip 原因：{bad[0]['reason'] if bad else None}")

# ---------------------------------------------------------------- 源目录异常 + CLI run
section("8. 源目录不存在 / CLI run 输出")
cfg = ok({"command": "snapshot"})["settings"]
# 还原默认模板，验证 CLI run 输出
ok({"command": "settings.save", "settings": dict(cfg, apkTemplate="{name}_v{version}", moduleTemplate="{name}_{version}", source=f"{SD}/NotExist")})
r = req({"command": "preview"})
check(r["ok"] is False and "源文件夹不存在" in r["error"], f"预览源目录不存在提示：{r.get('error')}")
p = subprocess.run([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "run"], capture_output=True, text=True)
check(p.returncode == 1 and "整理失败" in p.stderr and "源文件夹不存在" in p.stderr, "CLI run 源目录不存在返回 1 并提示")
ok({"command": "settings.save", "settings": dict(cfg, apkTemplate="{name}_v{version}", moduleTemplate="{name}_{version}", source=DL)})
make_mod_zip(f"{DL}/cli.zip", name="CLI模块", version="1.0", mid="cli")
p = subprocess.run([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "run"], capture_output=True, text=True)
check(p.returncode == 0 and "整理完成" in p.stdout and "CLI模块_1.0.zip" in p.stdout, f"CLI run 正常输出：{p.stdout.strip().splitlines()[:2]}")

# ---------------------------------------------------------------- 守护进程
section("9. 守护进程：自动整理 / 稳定等待 / 热更新 / 单实例 / 禁用退出")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=True, intervalSeconds=3, settleSeconds=3)})
start_daemon()
check(wait_daemon_ready(), "守护进程启动并 serviceRunning=true")
# 第二个实例应立即退出且不影响第一个
p2 = subprocess.run([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "daemon"], capture_output=True, text=True, timeout=5)
check(p2.returncode == 0, "重复启动的守护进程直接退出（单实例）")
check(ok({"command": "snapshot"})["serviceRunning"] is True, "原守护进程仍存活")
# 自动整理 + 稳定等待 3 秒
t0 = time.time()
make_mod_zip(f"{DL}/auto.zip", name="自动模块", version="1.0", mid="auto1")
time.sleep(1.8)
check(not os.path.exists(f"{DL}/模块/自动模块_1.0.zip"), "1.8 秒时未到稳定期不移动")
check(wait_for(lambda: os.path.exists(f"{DL}/模块/自动模块_1.0.zip"), timeout=12), "稳定期后自动移入目标")
elapsed = time.time() - t0
check(elapsed >= 2.9, f"自动移动耗时 ≥ 3 秒（{elapsed:.1f}s）")
h = ok({"command": "snapshot"})["history"]
check(h[0]["trigger"] == "auto" and h[0]["summary"]["moved"] == 1, "历史记录为 auto 触发")
last = ok({"command": "snapshot"})["last"]
check(last["trigger"] == "auto" and last["summary"]["moved"] >= 1, "last.json 记录 auto 结果")
# 热更新：关闭自动整理后不再移动
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False)})
time.sleep(1.5)
make_mod_zip(f"{DL}/paused.zip", name="暂停模块", version="1.0", mid="p1")
time.sleep(6)
check(os.path.exists(f"{DL}/paused.zip") and not os.path.exists(f"{DL}/模块/暂停模块_1.0.zip"), "关闭自动整理后新文件不被移动")
# 再开启：马上扫描并按新配置处理（把稳定等待改 0 验证热生效）
cfg = ok({"command": "snapshot"})["settings"]
t1 = time.time()
ok({"command": "settings.save", "settings": dict(cfg, autoSort=True, settleSeconds=0)})
check(wait_for(lambda: os.path.exists(f"{DL}/模块/暂停模块_1.0.zip"), timeout=8), "重新开启后立即按新设置整理")
check(time.time() - t1 <= 5, f"settle=0 热生效很快完成（{time.time()-t1:.1f}s）")
# 手动「立即整理」与守护进程互斥但可正常先后执行
make_mod_zip(f"{DL}/manual.zip", name="手动模块", version="1.0", mid="m1")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1, "守护进程运行时手动整理正常")
# 配置损坏时：不再改文件，守护进程把配置错误写进 last.json，snapshot 返回明确错误
cfg_good = ok({"command": "snapshot"})["settings"]
open(f"{STATE}/config.json", "w").write("{broken")
def last_has_config_error():
    try:
        return "配置错误" in (json.load(open(f"{STATE}/last.json")).get("error") or "")
    except Exception:
        return False
check(wait_for(last_has_config_error, timeout=9), "守护进程把配置错误写入 last.json")
r = req({"command": "snapshot"})
check(r["ok"] is False and "配置文件格式错误" in r["error"], f"配置损坏时 snapshot 返回错误：{r.get('error', '')[:40]}")
make_mod_zip(f"{DL}/whilebroken.zip", name="损坏期间", version="1.0", mid="wb")
time.sleep(3.5)
check(os.path.exists(f"{DL}/whilebroken.zip"), "配置损坏期间不会移动文件")
# 修复配置
ok({"command": "settings.save", "settings": dict(cfg_good, autoSort=True, intervalSeconds=3, settleSeconds=0)})
check(wait_for(lambda: os.path.exists(f"{DL}/模块/损坏期间_1.0.zip"), timeout=8), "修复配置后守护进程恢复自动整理")
# 禁用模块 → 守护进程自动退出
open(f"{MOD}/disable", "w").close()
check(wait_for(lambda: DAEMON.poll() is not None, timeout=6), "检测到 disable 标记后守护进程退出")
check(wait_for(lambda: ok({"command": "snapshot"})["serviceRunning"] is False, timeout=5), "退出后 serviceRunning=false")
os.remove(f"{MOD}/disable")
stop_daemon()
# 模块目录不存在 → 启动后立刻退出
shutil.rmtree(MOD)
p = subprocess.run([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "daemon"], capture_output=True, text=True, timeout=5)
check(p.returncode == 0, "模块目录不存在时守护进程直接退出")
os.makedirs(MOD)

# ---------------------------------------------------------------- 历史清空
section("10. history.clear")
ok({"command": "history.clear"})
snap = ok({"command": "snapshot"})
check(snap["history"] == [], "清空历史后为空数组")
r = req({"command": "undo"})
check(r["ok"] is False and "没有可以撤销" in r["error"], "清空历史后撤销提示无可撤销")

# ---------------------------------------------------------------- 部分撤销后继续撤销
section("11. 部分撤销后保留进度并继续")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False, settleSeconds=0)})
make_mod_zip(f"{DL}/pa.zip", name="部分A", version="1", mid="pa")
make_mod_zip(f"{DL}/pb.zip", name="部分B", version="1", mid="pb")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 2, "准备两个已整理文件")
open(f"{DL}/pb.zip", "wb").write(b"new download occupies source")
r = ok({"command": "undo"})
check(r["result"]["restored"] == 1 and r["result"]["conflicted"] == 1, f"首次部分撤销：{r['result']}")
snap = ok({"command": "snapshot"})
run0 = snap["history"][0]
check(run0["undone"] is False and run0["undoRestored"] == 1 and run0["undoRemaining"] == 1,
      f"部分撤销保留剩余进度：restored={run0.get('undoRestored')} remaining={run0.get('undoRemaining')}")
check(os.path.exists(f"{DL}/pa.zip") and os.path.exists(f"{DL}/模块/部分B_1.zip"), "A 已恢复，B 仍在目标")
os.remove(f"{DL}/pb.zip")
r = ok({"command": "undo"})
check(r["result"]["restored"] == 1 and r["result"]["conflicted"] == 0, f"排除冲突后继续撤销：{r['result']}")
run0 = ok({"command": "snapshot"})["history"][0]
check(run0["undone"] is True and run0["undoRestored"] == 2 and run0.get("undoRemaining", 0) == 0 and os.path.exists(f"{DL}/pb.zip"),
      "第二次撤销后两个文件全部恢复，累计恢复数为 2")
ok({"command": "holds.release", "all": True})

# ---------------------------------------------------------------- 状态文件损坏与修复
section("12. 历史/保护文件损坏：明确提示、不丢文件、可修复")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False, settleSeconds=0)})
open(f"{STATE}/history.json", "w").write("broken")
make_mod_zip(f"{DL}/hist.zip", name="历史警告", version="1", mid="hist")
r = req({"command": "run"})
check(r["ok"] is True and r["data"]["summary"]["moved"] == 1 and r["data"]["saved"] is False and "历史保存失败" in r["data"].get("warning", ""),
      f"历史损坏时文件照常整理但明确警告：{r.get('data', {}).get('warning', '')[:45]}")
check(os.path.exists(f"{DL}/模块/历史警告_1.zip") and not os.path.exists(f"{DL}/hist.zip"), "历史保存失败不回滚已移动文件")
snap = ok({"command": "snapshot"})
check("整理历史文件格式错误" in snap.get("historyError", "") and snap["history"] == [], "snapshot 返回 historyError 而不是静默清空")
check(open(f"{STATE}/history.json").read() == "broken", "历史损坏不会被自动覆盖")
ok({"command": "history.clear"})
snap = ok({"command": "snapshot"})
check("historyError" not in snap and snap["history"] == [], "清空历史可修复损坏文件")

open(f"{STATE}/holds.json", "w").write("broken")
make_mod_zip(f"{DL}/holdbad.zip", name="保护损坏", version="1", mid="holdbad")
r = req({"command": "run"})
check(r["ok"] is False and "读取撤销保护失败" in r["error"], f"保护损坏时停止整理：{r['error'][:45]}")
check(os.path.exists(f"{DL}/holdbad.zip"), "保护损坏时源文件保持不动")
snap = ok({"command": "snapshot"})
check("撤销保护文件格式错误" in snap.get("holdsError", "") and snap["holds"] == [], "snapshot 返回 holdsError")
r = ok({"command": "holds.release", "all": True})
check(r["holds"] == [], "全部放行可以重建损坏的保护文件")
snap = ok({"command": "snapshot"})
check("holdsError" not in snap, "修复后 holdsError 消失")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1 and os.path.exists(f"{DL}/模块/保护损坏_1.zip"), "修复后整理恢复")

# 撤销前保护文件损坏：必须先停止，不能恢复后才发现无法写保护
open(f"{STATE}/holds.json", "w").write("broken")
r = req({"command": "undo"})
check(r["ok"] is False and "读取撤销保护失败" in r["error"], f"撤销前保护损坏应明确失败：{r.get('error', '')[:50]}")
check(os.path.exists(f"{DL}/模块/保护损坏_1.zip") and not os.path.exists(f"{DL}/holdbad.zip"),
      "撤销前保护损坏时目标保持原位、源目录不产生半成品")
run0 = ok({"command": "snapshot"})["history"][0]
check(run0["undone"] is False and run0["items"][0]["status"] == "moved", "失败撤销不修改历史，可在修复后重试")
ok({"command": "holds.release", "all": True})
r = ok({"command": "undo"})
check(r["result"]["restored"] == 1 and os.path.exists(f"{DL}/holdbad.zip"), "修复保护文件后可重新撤销成功")

# ---------------------------------------------------------------- 跨文件系统移动
section("13. 跨存储移动（renameat2 EXDEV -> 安全复制）")
cross_base = next((p for p in (f"/run/user/{os.getuid()}", "/home/user") if os.path.isdir(p) and os.stat(DL).st_dev != os.stat(p).st_dev), None)
if cross_base:
    cross_dest = f"{cross_base}/apksort-e2e-{os.getpid()}"
    shutil.rmtree(cross_dest, ignore_errors=True)
    cfg = ok({"command": "snapshot"})["settings"]
    ok({"command": "settings.save", "settings": dict(cfg, moduleDest=cross_dest, autoSort=False, settleSeconds=0)})
    make_mod_zip(f"{DL}/cross.zip", name="跨存储", version="1", mid="cross")
    old_mtime = int(os.stat(f"{DL}/cross.zip").st_mtime)
    r = ok({"command": "run"})
    out = f"{cross_dest}/跨存储_1.zip"
    check(r["summary"]["moved"] == 1 and os.path.isfile(out) and not os.path.exists(f"{DL}/cross.zip"), "跨文件系统移动成功")
    with zipfile.ZipFile(out) as z:
        check("id=cross" in z.read("module.prop").decode(), "跨文件系统复制后 ZIP 内容完整")
    check(int(os.stat(out).st_mtime) == old_mtime, "跨文件系统移动保留修改时间")
    shutil.rmtree(cross_dest, ignore_errors=True)
else:
    SKIPS.append("当前环境没有可用的第二文件系统，跨存储实测跳过")

# ---------------------------------------------------------------- 真正并发的整理请求
section("14. 多个手动整理请求并发：run.lock 串行且只写一次历史")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False, settleSeconds=0)})
for i in range(5):
    make_mod_zip(f"{DL}/c{i}.zip", name=f"并发{i}", version="1", mid=f"c{i}")
from concurrent.futures import ThreadPoolExecutor
with ThreadPoolExecutor(max_workers=8) as pool:
    results = list(pool.map(lambda _: req({"command": "run"}), range(8)))
check(all(x["ok"] for x in results), "8 个并发整理请求全部正常返回")
check(sum(x["data"]["summary"]["moved"] for x in results) == 5, "同一批 5 个文件只被整理一次")
check(len(names(f"{DL}/模块")) == 5 and len([n for n in names(DL) if n.endswith(".zip")]) == 0, "并发后 5 个模块都只在目标目录")
snap = ok({"command": "snapshot"})
check(len(snap["history"]) == 1 and snap["history"][0]["summary"]["moved"] == 5, "并发整理只产生一条完整历史")
r = ok({"command": "undo"})
check(r["result"]["restored"] == 5 and r["result"]["conflicted"] == 0, "并发整理后一次撤销完整恢复 5 个文件")

# ---------------------------------------------------------------- WebUI 一键启动后台服务
section("15. service.start：冷启动 / 并发启动 / 重复启动 / 禁用拦截")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False, settleSeconds=0)})
with ThreadPoolExecutor(max_workers=6) as pool:
    starts = list(pool.map(lambda _: req({"command": "service.start"}), range(6)))
check(all(x["ok"] and x["data"]["serviceRunning"] for x in starts), "6 路并发冷启动请求都返回真实运行状态")
check(wait_daemon_ready(), "service.start 启动后心跳正常")
time.sleep(0.5)
daemon_info = json.load(open(f"{STATE}/daemon.json"))
check(daemon_info["pid"] > 0 and ok({"command": "snapshot"})["serviceRunning"], f"并发启动后只有一个有效守护进程：PID {daemon_info['pid']}")
check(stat.S_IMODE(os.stat(f"{STATE}/service.log").st_mode) == 0o600, "服务日志权限为 600")
r = ok({"command": "service.start"})
check(r["alreadyRunning"] is True and r["started"] is False and r["pid"] == daemon_info["pid"], "重复启动直接返回已在运行，不另起进程")
open(f"{MOD}/disable", "w").close()
r = req({"command": "service.start"})
check(r["ok"] is False and "模块已禁用" in r["error"], "禁用模块时拒绝启动后台服务")
check(wait_for(lambda: not ok({"command": "snapshot"})["serviceRunning"], timeout=6), "禁用后已运行的服务自动退出")
os.remove(f"{MOD}/disable")

# ---------------------------------------------------------------- v1.6 同名策略 / 分类整理
section("16. v1.6 同名策略（加编号/覆盖/跳过）与六类分类")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
check(cfg.get("schema") == 3 and cfg.get("conflict") == "rename" and [c["id"] for c in cfg["categories"]] == ["image", "video", "audio", "doc", "archive", "other"],
      f"v1.6 默认配置：schema={cfg.get('schema')} conflict={cfg.get('conflict')}")
check(all(c["enabled"] is False for c in cfg["categories"]), "分类默认全部关闭")
ok({"command": "settings.save", "settings": dict(cfg, autoSort=False, settleSeconds=0)})

def save16(**kw):
    base = ok({"command": "snapshot"})["settings"]
    base.update(kw)
    return req({"command": "settings.save", "settings": base})

def cat_of(cid, cs=None):
    return next(c for c in (cs or ok({"command": "snapshot"})["settings"]["categories"]) if c["id"] == cid)

# 覆盖：目标里已有同名旧文件，新文件替换它
os.makedirs(f"{DL}/模块", exist_ok=True)
open(f"{DL}/模块/模块A_1.zip", "wb").write(b"old content")
make_mod_zip(f"{DL}/a.zip", name="模块A", version="1", mid="ma")
cfg = ok({"command": "snapshot"})["settings"]
check(save16(conflict="overwrite")["ok"] is True, "切换到覆盖模式")
pv = ok({"command": "preview"})["summary"]
check(pv["moved"] == 1 and pv["overwritten"] == 1 and pv["skipped"] == 0, f"覆盖模式预览统计：{pv}")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1 and r["summary"]["overwritten"] == 1, f"覆盖整理统计：{r['summary']}")
check(not os.path.exists(f"{DL}/a.zip") and zipfile.is_zipfile(f"{DL}/模块/模块A_1.zip") and os.path.getsize(f"{DL}/模块/模块A_1.zip") > 100,
      "新模块覆盖了旧文件且源文件已移走")
check(r["items"][0].get("replaced") is True, f"历史条目标记 replaced：{r['items'][0].get('replaced')}")
res = ok({"command": "undo"})
check(res["result"]["restored"] == 1 and os.path.exists(f"{DL}/a.zip") and not os.path.exists(f"{DL}/模块/模块A_1.zip"),
      f"覆盖后撤销可把新文件放回：{res['result']}")
check("无法找回" in (res["result"].get("note") or ""), f"撤销提示旧文件已丢失：{res['result'].get('note')}")
ok({"command": "holds.release", "all": True})
for stale in (f"{DL}/模块/模块A_1.zip",):
    if os.path.exists(stale):
        os.remove(stale)

# 跳过：目标已有同名文件时源文件保持不动
open(f"{DL}/模块/模块A_1.zip", "wb").write(b"keep me")
make_mod_zip(f"{DL}/a.zip", name="模块A", version="1", mid="ma")
check(save16(conflict="skip")["ok"] is True, "切换到跳过模式")
pv = ok({"command": "preview"})
check(pv["summary"]["skipped"] == 1 and pv["summary"]["moved"] == 0, f"跳过模式预览统计：{pv['summary']}")
check(any(i["status"] == "plan" and "跳过" in i["reason"] for i in pv["items"]), "预览条目说明将跳过")
r = ok({"command": "run"})
check(r["summary"]["skipped"] == 1 and r["summary"]["moved"] == 0, f"跳过整理统计：{r['summary']}")
check(os.path.exists(f"{DL}/a.zip") and open(f"{DL}/模块/模块A_1.zip", "rb").read() == b"keep me", "跳过时新旧文件都没动")
last_items = ok({"command": "snapshot"})["last"]["items"]
check(last_items and last_items[0]["status"] == "skipped", f"last 记录 skipped 状态：{last_items[0]['status'] if last_items else None}")
os.remove(f"{DL}/a.zip")
os.remove(f"{DL}/模块/模块A_1.zip")

# 加编号：默认模式两份都保留
make_mod_zip(f"{DL}/a.zip", name="模块A", version="1", mid="ma")
make_mod_zip(f"{DL}/模块/模块A_1.zip", name="旧模块", version="0", mid="old")
check(save16(conflict="rename")["ok"] is True, "切回加编号模式")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1 and r["items"][0]["newName"] == "模块A_1 (2).zip", f"加编号结果：{r['items'][0].get('newName')}")
check(os.path.exists(f"{DL}/模块/模块A_1.zip") and os.path.exists(f"{DL}/模块/模块A_1 (2).zip"), "两份文件都在")
ok({"command": "undo"})
ok({"command": "holds.release", "all": True})
for n in names(f"{DL}/模块"):
    os.remove(f"{DL}/模块/{n}")
for n in names(DL):
    if n.endswith(".zip"):
        os.remove(f"{DL}/{n}")

# 分类：图片/文档/压缩包，模板带 {date}/{ext}
cs = []
for c in ok({"command": "snapshot"})["settings"]["categories"]:
    c = dict(c)
    if c["id"] == "image":
        c.update(enabled=True, dest=f"{DL}/图片", template="{date}_{original}")
    elif c["id"] == "doc":
        c.update(enabled=True, dest=f"{DL}/文档", template="{original}")
    elif c["id"] == "archive":
        c.update(enabled=True, dest=f"{DL}/压缩包", template="{ext}-{name}")
    cs.append(c)
r = save16(moduleEnabled=False, categories=cs)
check(r["ok"] is True, f"保存分类设置：{r.get('error', '')}")
shutil.copy(f"{SAMPLES}/helloworld.apk", f"{DL}/照片.HEIC")
open(f"{DL}/合同.pdf", "wb").write(b"pdf-ish")
with zipfile.ZipFile(f"{DL}/资料.zip", "w") as z:
    z.writestr("说明.txt", "普通压缩包，没有 module.prop")
open(f"{DL}/歌.mp3", "wb").write(b"mp3")
open(f"{DL}/未知.bin", "wb").write(b"bin")
shutil.copy(f"{SAMPLES}/sortify.zip", f"{DL}/sortify.zip")
day = time.strftime("%Y-%m-%d", time.localtime(os.stat(f"{DL}/照片.HEIC").st_mtime))
pv = ok({"command": "preview"})
moved = sorted(i["fileName"] for i in pv["items"] if i["status"] == "plan")
check(moved == ["合同.pdf", "照片.HEIC", "资料.zip"], f"分类预览只含已开启类型：{moved}")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 3 and r["summary"]["failed"] == 0, f"分类整理统计：{r['summary']}")
check(os.path.exists(f"{DL}/图片/{day}_照片.HEIC"), f"图片按 {{date}} 命名并识别大写扩展名：{names(f'{DL}/图片')}")
check(os.path.exists(f"{DL}/文档/合同.pdf") and os.path.exists(f"{DL}/压缩包/zip-资料.zip"),
      f"文档与压缩包落位：{names(f'{DL}/文档')} / {names(f'{DL}/压缩包')}")
check(os.path.exists(f"{DL}/歌.mp3") and os.path.exists(f"{DL}/未知.bin") and os.path.exists(f"{DL}/sortify.zip"),
      "未开启的音频/其他/模块 zip 都保持不动")
check(os.path.exists(f"{DL}/sortify.zip") and not os.path.exists(f"{DL}/压缩包/zip-sortify.zip"), "模块 zip 没被当成压缩包搬走")

# 打开音频与其他：剩余文件被收走
cs = []
for c in ok({"command": "snapshot"})["settings"]["categories"]:
    c = dict(c)
    if c["id"] == "audio":
        c.update(enabled=True, dest=f"{DL}/音频")
    if c["id"] == "other":
        c.update(enabled=True, dest=f"{DL}/其他")
    cs.append(c)
check(save16(categories=cs)["ok"] is True, "开启音频与其他分类")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 2 and os.path.exists(f"{DL}/音频/歌.mp3") and os.path.exists(f"{DL}/其他/未知.bin"),
      f"音频/其他收尾：{r['summary']} 音频={names(f'{DL}/音频')} 其他={names(f'{DL}/其他')}")
check(os.path.exists(f"{DL}/sortify.zip"), "模块整理仍关闭时模块 zip 不动")

# 配置校验：非法值全部拒绝
cfg = ok({"command": "snapshot"})["settings"]
for label, kw in [
    ("非法 conflict", {"conflict": "merge"}),
    ("未知分类", {"categories": [dict(cfg["categories"][0], id="music")] + cfg["categories"][1:]}),
    ("分类目标等于源", {"categories": [dict(cfg["categories"][0], enabled=True, dest=cfg["source"])] + cfg["categories"][1:]}),
    ("分类目标在系统目录", {"categories": [dict(cfg["categories"][0], enabled=True, dest="/system/x")] + cfg["categories"][1:]}),
    ("分类模板无稳定变量", {"categories": [dict(cfg["categories"][0], enabled=True, dest=f"{DL}/图片", template="{ext}")] + cfg["categories"][1:]}),
]:
    r = save16(**kw)
    check(r["ok"] is False, f"拒绝{label}：{r.get('error', '')[:40]}")

# 旧版 schema 1 配置自动迁移
v1 = dict(cfg)
v1.update(schema=1, intervalSeconds=11, conflict=None, categories=None)
v1.pop("conflict")
v1.pop("categories")
r = req({"command": "settings.save", "settings": v1})
check(r["ok"] is True, f"schema 1 配置可保存：{r.get('error', '')}")
mig = r["data"]
check(mig["schema"] == 3 and mig["conflict"] == "rename" and len(mig["categories"]) == 6 and mig["excludes"] == [] and mig["notify"] is False, "迁移后补默认 conflict、六类分类与 v1.7 字段")
check(mig["intervalSeconds"] == 11, "迁移保留原有间隔设置")

# ---------------------------------------------------------------- v1.7 排除 / 日期子文件夹 / 通知
section("17. v1.7 排除规则 / 日期子文件夹 / 整理通知")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
check(cfg.get("schema") == 3 and cfg.get("excludes") == [] and cfg.get("notify") is False, f"v1.7 默认配置：schema={cfg.get('schema')}")
cs = []
for c in cfg["categories"]:
    c = dict(c)
    if c["id"] == "image":
        c.update(enabled=True, dest=f"{DL}/图片", dateFolders="month")
    cs.append(c)
r = req({"command": "settings.save", "settings": dict(cfg, autoSort=False, settleSeconds=0, apkEnabled=False,
                                                        moduleEnabled=False, notify=True,
                                                        excludes=["*.part", "广告*.jpg", "*.PART"], categories=cs)})
check(r["ok"] is True, f"保存排除/通知/日期子文件夹：{r.get('error', '')}")
saved = r["data"]
check(saved["excludes"] == ["*.part", "广告*.jpg"] and saved["notify"] is True, f"排除规则去重去空：{saved['excludes']}")
check(next(c for c in saved["categories"] if c["id"] == "image")["dateFolders"] == "month", "图片按年月分子文件夹已保存")

open(f"{DL}/正常.png", "wb").write(b"png")
open(f"{DL}/广告图.jpg", "wb").write(b"jpg")
open(f"{DL}/草稿.part", "wb").write(b"part")
stamp = time.mktime((2026, 3, 5, 12, 0, 0, 0, 0, -1))
os.utime(f"{DL}/正常.png", (stamp, stamp))
pv = ok({"command": "preview"})
check(pv["summary"]["candidates"] == 1 and pv["items"][0]["destDir"] == f"{DL}/图片/2026-03", f"预览按年月目录：{pv['summary']} {pv['items'][0].get('destDir')}")

fake = f"{ROOT}/fakebin"
os.makedirs(fake, exist_ok=True)
log = f"{ROOT}/notify.log"
if os.path.exists(log):
    os.remove(log)
with open(f"{fake}/cmd", "w") as fh:
    fh.write('#!/bin/sh\nprintf "%s\\n" "$*" >> "$APKSORT_NOTIFY_LOG"\n')
os.chmod(f"{fake}/cmd", 0o755)
env = dict(os.environ, PATH=f"{fake}:{os.environ.get('PATH', '')}", APKSORT_NOTIFY_LOG=log)
p = subprocess.run([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "run"], capture_output=True, text=True, env=env)
check(p.returncode == 0, f"CLI 整理成功：{p.stderr[:40]}")
check(os.path.exists(f"{DL}/图片/2026-03/正常.png"), f"文件落到年月目录：{names(f'{DL}/图片/2026-03') if os.path.isdir(f'{DL}/图片/2026-03') else '目录不存在'}")
check(os.path.exists(f"{DL}/广告图.jpg") and os.path.exists(f"{DL}/草稿.part"), "被排除的文件保持不动")
notify_log = open(log).read() if os.path.exists(log) else ""
check("notification post" in notify_log and "已整理 1 个文件" in notify_log, f"整理后发出通知：{notify_log.strip()[:80]}")

r = req({"command": "settings.save", "settings": dict(saved, excludes=["a/b"])})
check(r["ok"] is False, f"拒绝带路径的排除规则：{r.get('error', '')[:40]}")
r = req({"command": "settings.save", "settings": dict(saved, categories=[dict(c, dateFolders="day") for c in saved["categories"]])})
check(r["ok"] is False, f"拒绝非法日期选项：{r.get('error', '')[:40]}")

# 关闭通知后不再调用 cmd
ok({"command": "settings.save", "settings": dict(saved, notify=False)})
open(f"{DL}/第二张.png", "wb").write(b"png2")
os.utime(f"{DL}/第二张.png", (stamp, stamp))
if os.path.exists(log):
    os.remove(log)
p = subprocess.run([BIN, "--state", STATE, "--storage", SD, "--module", MOD, "run"], capture_output=True, text=True, env=env)
check(p.returncode == 0 and os.path.exists(f"{DL}/图片/2026-03/第二张.png"), "关闭通知后照常整理")
check(not os.path.exists(log), "关闭通知后没有调用 cmd")

# ---------------------------------------------------------------- v1.9 递归 / 大小过滤 / 空目录
section("18. v1.9 子目录递归 / 文件大小过滤 / 空目录清理")
reset_env()
subprocess.run([BIN, "--state", STATE, "--storage", SD, "init"], check=True, capture_output=True)
cfg = ok({"command": "snapshot"})["settings"]
check(cfg.get("recursive") is False and cfg.get("cleanupEmptyDirs") is False and cfg.get("minSizeMB") == 0 and cfg.get("maxSizeMB") == 0,
      "v1.9 新功能默认全部关闭/不限制")
cs = [dict(c, enabled=(c["id"] == "doc"), dest=(f"{DL}/文档" if c["id"] == "doc" else c["dest"])) for c in cfg["categories"]]
r = req({"command": "settings.save", "settings": dict(cfg, autoSort=False, settleSeconds=0, apkEnabled=False,
                                                        moduleEnabled=False, categories=cs, recursive=True,
                                                        cleanupEmptyDirs=True, minSizeMB=0.001, maxSizeMB=0.01)})
check(r["ok"] is True, f"保存递归/大小/空目录设置：{r.get('error', '')}")
large = f"{DL}/待整理/深层/大.txt"
os.makedirs(os.path.dirname(large), exist_ok=True)
open(large, "wb").write(b"x" * 2048)
open(f"{DL}/小.txt", "wb").write(b"small")
open(f"{DL}/小.txt", "ab").close()
os.makedirs(f"{DL}/空目录", exist_ok=True)
os.makedirs(f"{DL}/文档", exist_ok=True)
open(f"{DL}/文档/已有.txt", "wb").write(b"keep")
pv = ok({"command": "preview"})
check(pv["summary"]["moved"] == 1 and len(pv["items"]) == 1 and pv["items"][0]["fileName"] == "大.txt",
      f"递归预览只包含大小合格的子目录文件：{pv['summary']}")
check(os.path.exists(large) and os.path.exists(f"{DL}/待整理/深层") and not pv["summary"].get("removedDirs"),
      "递归预览不动文件也不删目录")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 1 and r["summary"].get("removedDirs") == 3, f"实际整理与空目录统计：{r['summary']}")
check(os.path.exists(f"{DL}/文档/大.txt") and not os.path.exists(large), "子目录文件移入文档目录")
check(os.path.exists(f"{DL}/小.txt") and os.path.exists(f"{DL}/文档/已有.txt"), "大小不合格文件与目标已有文件均保留")
check(not os.path.exists(f"{DL}/待整理") and not os.path.exists(f"{DL}/空目录") and os.path.isdir(DL) and os.path.isdir(f"{DL}/文档"),
      "只清理源目录内部的空目录，源根与目标目录保留")
u = ok({"command": "undo"})["result"]
check(u["restored"] == 1 and os.path.exists(large), "递归整理撤销后恢复到原子目录")
r = ok({"command": "run"})
check(r["summary"]["moved"] == 0 and os.path.exists(large), "撤销保护在子目录中同样生效")
r = req({"command": "settings.save", "settings": dict(cfg, recursive=True, minSizeMB=2, maxSizeMB=1)})
check(r["ok"] is False, f"拒绝大小上限小于下限：{r.get('error', '')[:45]}")

print()
if SKIPS:
    print("SKIPPED:", "; ".join(SKIPS))
if FAILS:
    print(f"FAILED: {len(FAILS)}")
    for f in FAILS:
        print(" -", f)
    sys.exit(1)
print("ALL PASSED")