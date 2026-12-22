#!/usr/bin/env python3
"""WebUI 端到端回归测试（v1.6）：
- 正常连接、预览、保存（预览作废）、整理、稳定等待、撤销、放行
- 断线恢复：连接失败时刷新按钮仍可点、整理按钮禁用，恢复后刷新回到「服务运行中」
- 清空历史：页面内两段确认（不弹原生 confirm），4 秒后自动恢复，确认后历史清空且文件不受影响
- 全程零 console error / pageerror / 原生弹窗
"""
import json
import os
import shutil
import signal
import subprocess
import sys
import threading
from functools import partial
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer

from playwright.sync_api import sync_playwright

WEBROOT = "/tmp/apk-web-test/webroot"
OUT = "/tmp/apk-web-test/shots"
STATE = "/tmp/apktest/state"
DL = "/tmp/apktest/sdcard/Download"
PROP = os.path.join(os.path.dirname(__file__), "..", "module", "module.prop")
VERSION = next(line.split("=", 1)[1].strip() for line in open(PROP) if line.startswith("version="))
os.makedirs(OUT, exist_ok=True)

# 每次运行都从工程自带的 testdata 重新放好样本，避免上次测试把文件移走导致假失败。
TESTDATA = os.path.join(os.path.dirname(__file__), "..", "testdata")
os.makedirs(DL, exist_ok=True)
for sample in ("helloworld.apk", "scene.apk", "sortify.zip"):
    shutil.copy2(os.path.join(TESTDATA, sample), os.path.join(DL, sample))

# 每次测试都从干净状态开始：清空状态目录与下载目录里的旧分类/目标文件夹，再写入统一基线配置。
import base64
import time as _time

SCRIPT = "/data/adb/modules/apksort/apksort.sh"


def sh_req(payload):
    raw = base64.b64encode(json.dumps(payload).encode()).decode()
    proc = subprocess.run(["sh", SCRIPT, "request", raw], capture_output=True, text=True)
    return json.loads(proc.stdout or "{}")


def reset_state():
    try:
        pid = json.load(open(f"{STATE}/daemon.json"))["pid"]
        os.kill(pid, signal.SIGTERM)
        _time.sleep(0.5)
    except Exception:
        pass
    for entry in os.listdir(DL):
        path = os.path.join(DL, entry)
        if os.path.isdir(path) and not os.path.islink(path):
            shutil.rmtree(path)
        elif entry not in ("helloworld.apk", "scene.apk", "sortify.zip"):
            os.remove(path)
    shutil.rmtree(STATE, ignore_errors=True)
    os.makedirs(STATE, mode=0o700, exist_ok=True)
    subprocess.run(["sh", SCRIPT, "init"], capture_output=True, text=True)
    cfg = {
        "schema": 2, "autoSort": False, "intervalSeconds": 3, "settleSeconds": 0,
        "source": "/sdcard/Download",
        "apkEnabled": True, "apkDest": "/sdcard/Download/应用", "apkTemplate": "{name}_v{version}",
        "moduleEnabled": True, "moduleDest": "/sdcard/Download/模块", "moduleTemplate": "{name}_{version}",
        "conflict": "rename", "dedupe": False,
        "categories": [
            {"id": "image", "enabled": False, "dest": "/sdcard/Download/图片", "template": "{original}"},
            {"id": "video", "enabled": False, "dest": "/sdcard/Download/视频", "template": "{original}"},
            {"id": "audio", "enabled": False, "dest": "/sdcard/Download/音频", "template": "{original}"},
            {"id": "doc", "enabled": False, "dest": "/sdcard/Download/文档", "template": "{original}"},
            {"id": "archive", "enabled": False, "dest": "/sdcard/Download/压缩包", "template": "{original}"},
            {"id": "other", "enabled": False, "dest": "/sdcard/Download/其他", "template": "{original}"},
        ],
    }
    saved = sh_req({"command": "settings.save", "settings": cfg})
    assert saved.get("ok"), saved
    subprocess.Popen(["sh", SCRIPT, "daemon"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    for _ in range(50):
        snap = sh_req({"command": "snapshot"})
        if snap.get("ok") and snap["data"].get("serviceRunning"):
            return
        _time.sleep(0.2)
    raise RuntimeError("守护进程启动失败")


reset_state()

failures = []
checks = 0


def check(cond, msg):
    global checks
    checks += 1
    if cond:
        print(f"  ok   {msg}")
    else:
        print(f"  FAIL {msg}")
        failures.append(msg)


class Handler(SimpleHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        if self.path != "/exec":
            self.send_response(404)
            self.end_headers()
            return
        length = int(self.headers.get("Content-Length", "0"))
        data = json.loads(self.rfile.read(length) or b"{}")
        cmd = data.get("cmd", "")
        try:
            proc = subprocess.run(cmd, shell=True, capture_output=True, text=True, timeout=60)
            body = {"errno": proc.returncode, "stdout": proc.stdout, "stderr": proc.stderr}
        except Exception as exc:  # noqa: BLE001
            body = {"errno": -1, "stdout": "", "stderr": str(exc)}
        payload = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)


server = ThreadingHTTPServer(("127.0.0.1", 0), partial(Handler, directory=WEBROOT))
port = server.server_address[1]
threading.Thread(target=server.serve_forever, daemon=True).start()

KSU_SHIM = """
window.__ksuFail = false;
window.__delayNextSnapshot = 0;
window.__staleCaptured = 0;
window.ksu = {
  exec: function (cmd, opts, cbName) {
    if (window.__ksuFail) {
      setTimeout(function () { window[cbName](-1, '', '模拟：设备连接中断'); }, 20);
      return;
    }
    const isSnapshot = cmd.includes('eyJjb21tYW5kIjoic25hcHNob3QifQ==');
    const delay = isSnapshot ? window.__delayNextSnapshot : 0;
    if (delay) window.__delayNextSnapshot = 0;
    fetch('/exec', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({cmd})})
      .then(r => r.json())
      .then(d => {
        if (delay) {
          window.__staleCaptured++;
          setTimeout(() => window[cbName](d.errno, d.stdout, d.stderr), delay);
        } else {
          window[cbName](d.errno, d.stdout, d.stderr);
        }
      })
      .catch(e => window[cbName](-1, '', String(e)));
  }
};
"""

errors = []
dialogs = []
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path="/usr/local/bin/chromium", headless=True, args=["--no-sandbox"])
    ctx = browser.new_context(viewport={"width": 412, "height": 915}, device_scale_factor=2, locale="zh-CN")
    page = ctx.new_page()
    page.on("console", lambda m: errors.append(f"console.{m.type}: {m.text}") if m.type == "error" else None)
    page.on("pageerror", lambda e: errors.append(f"pageerror: {e}"))
    page.on("dialog", lambda d: (dialogs.append(d.message), d.dismiss()))
    page.add_init_script(KSU_SHIM)
    page.goto(f"http://127.0.0.1:{port}/index.html")
    page.wait_for_function("document.getElementById('status-line').textContent.includes('上次检查') || document.getElementById('status-line').textContent.includes('还没有')", timeout=15000)
    print("== 1. 首页加载 ==")
    check(page.text_content("#service-badge") == "服务运行中", f"服务徽标：{page.text_content('#service-badge')}")
    check(page.text_content("#version-label") == f"v{VERSION}", f"版本标签：{page.text_content('#version-label')}")
    check(page.text_content("#author-label").strip() == "作者：芥末耶的天", f"作者标签：{page.text_content('#author-label').strip()}")
    check("芥末耶的天" in page.text_content("footer"), "页脚显示作者")
    check(page.is_disabled("#btn-save") and "没有未保存" in page.text_content("#dirty-label"), f"首次加载没有假改动：{page.text_content('#dirty-label')}")
    page.screenshot(path=f"{OUT}/01-home.png", full_page=True)

    print("== 2. 断线恢复（刷新按钮不能锁死） ==")
    page.evaluate("window.__ksuFail = true")
    page.click("#btn-refresh")
    page.wait_for_function("document.getElementById('service-badge').textContent === '连接失败'", timeout=10000)
    check(page.text_content("#service-badge") == "连接失败", "断线后徽标显示连接失败")
    check(not page.is_disabled("#btn-refresh"), "连接失败后「刷新」按钮仍可点")
    check(page.is_disabled("#btn-run"), "连接失败后「立即整理」按钮禁用")
    check(page.is_disabled("#btn-preview"), "连接失败后「扫描预览」按钮禁用")
    check("模拟：设备连接中断" in page.text_content("#notice"), f"断线提示：{page.text_content('#notice')[:60]}")
    page.screenshot(path=f"{OUT}/01b-offline.png", full_page=True)
    # 仍在断线状态时再点一次刷新（模拟用户重试），仍不锁死
    page.click("#btn-refresh")
    page.wait_for_function("!document.getElementById('btn-refresh').disabled", timeout=10000)
    check(not page.is_disabled("#btn-refresh"), "断线重试失败后刷新按钮依然可点")
    # 恢复连接后点刷新
    page.evaluate("window.__ksuFail = false")
    page.click("#btn-refresh")
    page.wait_for_function("document.getElementById('service-badge').textContent === '服务运行中'", timeout=10000)
    check(page.text_content("#service-badge") == "服务运行中", "恢复后点刷新徽标回到服务运行中")
    check(not page.is_disabled("#btn-run") and not page.is_disabled("#btn-preview"), "恢复后整理/预览按钮解除禁用")

    print("== 2b. 后台服务停止后从 WebUI 一键启动 ==")
    old_pid = json.load(open(f"{STATE}/daemon.json"))["pid"]
    os.kill(old_pid, signal.SIGTERM)
    page.click("#btn-refresh")
    page.wait_for_function("document.getElementById('service-badge').textContent === '服务未运行'", timeout=15000)
    check(page.locator("#btn-start-service").is_visible() and not page.is_disabled("#btn-start-service"),
          "服务停止后显示可用的「启动服务」按钮")
    page.click("#btn-start-service")
    page.wait_for_function("document.getElementById('notice').textContent.includes('后台服务已启动')", timeout=15000)
    check(page.text_content("#service-badge") == "服务运行中", "一键启动后服务徽标恢复运行中")
    new_pid = json.load(open(f"{STATE}/daemon.json"))["pid"]
    check(new_pid != old_pid, f"后台进程已重新创建：{old_pid} → {new_pid}")
    check(page.locator("#btn-start-service").is_hidden(), "服务运行后启动按钮自动隐藏")

    print("== 3. 预览 -> 保存设置后旧预览作废 ==")
    page.click("#btn-preview")
    page.wait_for_selector("#preview-box:not([hidden]) .item", timeout=15000)
    check(page.locator("#preview-list .item").count() == 3, f"预览条目数：{page.locator('#preview-list .item').count()}")
    page.screenshot(path=f"{OUT}/02-preview.png", full_page=True)

    page.fill("#apk-dest", "/tmp/apktest/sdcard/Download/应用")
    check(page.text_content("#dirty-label") != "", f"修改后显示未保存提示：{page.text_content('#dirty-label')}")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('设置已保存')", timeout=15000)
    check(page.locator("#preview-box").is_hidden(), "保存设置后旧预览区自动隐藏（预览作废）")
    with open(f"{STATE}/config.json") as fh:
        cfg = json.load(fh)
    check(cfg["apkDest"] == "/tmp/apktest/sdcard/Download/应用", f"保存的 apkDest：{cfg['apkDest']}")

    print("== 4. 稳定等待时间：预设 / 自定义越界拦截 ==")
    page.select_option("#settle-preset", "60")
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent === '设置已保存。自动整理会按新设置运行。'", timeout=15000)
    with open(f"{STATE}/config.json") as fh:
        cfg = json.load(fh)
    check(cfg["settleSeconds"] == 60, f"预设 60 秒保存成功：{cfg['settleSeconds']}")
    page.select_option("#settle-preset", "custom")
    check(page.locator("#settle-custom").is_visible(), "自定义输入框显示")
    page.fill("#settle-custom", "90000")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('86400')", timeout=15000)
    check("86400" in page.text_content("#notice"), f"越界拦截提示：{page.text_content('#notice')}")
    page.fill("#settle-custom", "17")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('设置已保存')", timeout=15000)
    with open(f"{STATE}/config.json") as fh:
        cfg = json.load(fh)
    check(cfg["settleSeconds"] == 17, f"自定义 17 秒保存成功：{cfg['settleSeconds']}")
    page.screenshot(path=f"{OUT}/03b-settle.png", full_page=True)

    print("== 4b. 过期静默刷新不能覆盖新设置 ==")
    page.evaluate("window.__delayNextSnapshot = 1500; document.dispatchEvent(new Event('visibilitychange'))")
    page.wait_for_function("window.__staleCaptured === 1", timeout=10000)
    new_dest = "/tmp/apktest/sdcard/Download/新应用"
    page.fill("#apk-dest", new_dest)
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('设置已保存')", timeout=15000)
    page.wait_for_timeout(1800)  # 等旧快照在新快照之后返回
    check(page.input_value("#apk-dest") == new_dest, "晚到的旧快照没有覆盖刚保存的目标文件夹")
    check(page.text_content("#service-badge") == "服务运行中", "晚到的旧快照没有覆盖最新连接状态")

    print("== 5. 立即整理 ==")
    page.click("#btn-run")
    page.wait_for_function("document.getElementById('notice').textContent.includes('整理完成')", timeout=20000)
    check("整理 3 个" in page.text_content("#notice"), f"整理结果提示：{page.text_content('#notice')}")
    page.wait_for_selector("#last-result:not([hidden]) .item", timeout=15000)
    check(page.locator("#last-result .item").count() == 3, f"上次结果条目：{page.locator('#last-result .item').count()}")
    check(page.locator("#history-list .run").count() == 1, f"历史记录条数：{page.locator('#history-list .run').count()}")
    page.screenshot(path=f"{OUT}/03-after-run.png", full_page=True)

    print("== 6. 撤销 / 撤销保护 / 单个放行 / 全部放行 ==")
    page.click("#btn-undo")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已撤销')", timeout=15000)
    check("恢复 3 个" in page.text_content("#notice"), f"撤销提示：{page.text_content('#notice')[:70]}")
    page.wait_for_selector("#holds-box:not([hidden]) .hold-item", timeout=10000)
    check(page.locator("#holds-list .hold-item").count() == 3, f"撤销后受保护文件数：{page.locator('#holds-list .hold-item').count()}")
    page.screenshot(path=f"{OUT}/04-after-undo.png", full_page=True)
    page.locator("#holds-list .hold-item .text-btn").first.click()
    page.wait_for_function("document.getElementById('notice').textContent.includes('已放行')", timeout=15000)
    page.wait_for_function("document.querySelectorAll('#holds-list .hold-item').length === 2", timeout=10000)
    check(page.locator("#holds-list .hold-item").count() == 2, "单个放行后剩余 2 个保护")
    page.click("#btn-release-all")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已全部放行')", timeout=15000)
    page.wait_for_selector("#holds-box", state="hidden", timeout=10000)
    check(page.locator("#holds-box").is_hidden(), "全部放行后保护区域隐藏")
    if page.locator("#history-list details").count():
        page.locator("#history-list details summary").first.click()
    page.screenshot(path=f"{OUT}/05-history.png", full_page=True)

    print("== 7. 清空历史：页面内两段确认 + 超时自动复位 ==")
    before_runs = page.locator("#history-list .run").count()
    check(before_runs >= 1 and page.text_content("#btn-clear-history") == "清空历史", f"清空前有 {before_runs} 条记录")
    page.click("#btn-clear-history")
    page.wait_for_function("document.getElementById('btn-clear-history').textContent === '再点一次确认清空'", timeout=5000)
    check(page.text_content("#btn-clear-history") == "再点一次确认清空", "首次点击变为「再点一次确认清空」")
    check("再点一次" in page.text_content("#notice"), f"首次点击给出确认提示：{page.text_content('#notice')[:50]}")
    check(page.locator("#history-list .run").count() == before_runs, "首次点击不清空历史")
    check(len(dialogs) == 0, "全程没有弹出原生 confirm 对话框")
    page.wait_for_function("document.getElementById('btn-clear-history').textContent === '清空历史'", timeout=7000)
    check(page.text_content("#btn-clear-history") == "清空历史", "等待约 4 秒后按钮文字自动复位，历史仍在")
    check(page.locator("#history-list .run").count() == before_runs, "超时复位后历史未被清空")
    # 正式两连点
    page.click("#btn-clear-history")
    page.wait_for_function("document.getElementById('btn-clear-history').textContent === '再点一次确认清空'", timeout=5000)
    page.click("#btn-clear-history")
    page.wait_for_function("document.getElementById('notice').textContent.includes('历史已清空')", timeout=15000)
    check(page.locator("#history-list .run").count() == 0, "确认后历史记录清空")
    check(page.locator("#history-list .empty").count() == 1, "清空后显示空状态提示")
    page.wait_for_function("document.getElementById('btn-clear-history').textContent === '清空历史'", timeout=5000)
    check(page.text_content("#btn-clear-history") == "清空历史", "清空完成后按钮文字恢复为「清空历史」")
    page.wait_for_function("document.getElementById('btn-clear-history').disabled === true", timeout=5000)
    check(page.is_disabled("#btn-clear-history"), "历史为空时清空按钮禁用")
    remaining = sorted(os.listdir(DL))
    check(set(["helloworld.apk", "scene.apk", "sortify.zip"]).issubset(set(remaining)), f"清空历史不影响已整理/撤销回的文件：{remaining}")
    page.screenshot(path=f"{OUT}/06-cleared.png", full_page=True)

    print("== 8. 部分撤销后 WebUI 可继续撤销 ==")
    page.click("#btn-run")
    page.wait_for_function("document.getElementById('notice').textContent.includes('整理完成')", timeout=15000)
    with open(f"{DL}/sortify.zip", "wb") as fh:
        fh.write(b"new download blocks undo")
    page.click("#btn-undo")
    page.wait_for_function("document.getElementById('notice').textContent.includes('部分撤销')", timeout=15000)
    check("恢复 2 个" in page.text_content("#notice") and "冲突 1 个" in page.text_content("#notice"),
          f"部分撤销提示：{page.text_content('#notice')[:85]}")
    check("部分撤销" in page.text_content("#history-list"), "历史显示部分撤销标签")
    check(not page.is_disabled("#btn-undo"), "仍有冲突文件时撤销按钮保持可用")
    os.remove(f"{DL}/sortify.zip")
    page.click("#btn-undo")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已撤销上次整理')", timeout=15000)
    check("恢复 1 个" in page.text_content("#notice"), "排除冲突后再次点击恢复剩余文件")
    check("已撤销" in page.text_content("#history-list") and "恢复 3" in page.text_content("#history-list"),
          "历史显示全部撤销并累计恢复 3 个")
    page.click("#btn-release-all")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已全部放行')", timeout=15000)

    print("== 8b. 撤销前保护损坏：不移动文件，修复后可重试 ==")
    page.click("#btn-run")
    page.wait_for_function("document.getElementById('notice').textContent.includes('整理完成')", timeout=15000)
    with open(f"{STATE}/holds.json", "w") as fh:
        fh.write("broken")
    page.click("#btn-undo")
    page.wait_for_function("document.getElementById('notice').textContent.includes('读取撤销保护失败')", timeout=15000)
    check(all(not os.path.exists(f"{DL}/{name}") for name in ("helloworld.apk", "scene.apk", "sortify.zip")),
          "保护损坏时撤销没有把任何文件提前移回源目录")
    page.wait_for_function("!document.getElementById('btn-undo').disabled", timeout=10000)
    check(not page.is_disabled("#btn-undo"), "撤销前失败后仍保留重试入口")
    page.click("#btn-release-all")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已全部放行')", timeout=15000)
    page.click("#btn-undo")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已撤销上次整理')", timeout=15000)
    check("恢复 3 个" in page.text_content("#notice"), "修复保护文件后重试撤销完整恢复 3 个文件")
    page.click("#btn-release-all")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已全部放行')", timeout=15000)

    print("== 9. 历史/保护损坏在 WebUI 中可见并可修复 ==")
    with open(f"{STATE}/history.json", "w") as fh:
        fh.write("broken")
    page.click("#btn-refresh")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已刷新')", timeout=15000)
    check("整理历史文件格式错误" in page.text_content("#history-list"), "历史损坏错误显示在历史区域")
    check(not page.is_disabled("#btn-clear-history"), "历史损坏时清空按钮仍可用于修复")
    page.click("#btn-clear-history")
    page.wait_for_function("document.getElementById('btn-clear-history').textContent === '再点一次确认清空'", timeout=5000)
    page.click("#btn-clear-history")
    page.wait_for_function("document.getElementById('notice').textContent.includes('历史已清空')", timeout=15000)
    check(json.load(open(f"{STATE}/history.json"))["runs"] == [], "WebUI 清空后历史文件恢复为合法 JSON")

    with open(f"{STATE}/holds.json", "w") as fh:
        fh.write("broken")
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-refresh")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已刷新')", timeout=15000)
    check(page.locator("#holds-box").is_visible() and "撤销保护文件格式错误" in page.text_content("#holds-box"),
          "保护文件损坏时显示错误和修复入口")
    check(not page.is_disabled("#btn-release-all"), "保护损坏时全部放行按钮可用于修复")
    page.click("#btn-release-all")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已全部放行')", timeout=15000)
    page.wait_for_selector("#holds-box", state="hidden", timeout=10000)
    check(json.load(open(f"{STATE}/holds.json")) == [], "WebUI 全部放行后保护文件恢复为合法空数组")

    print("== 10. 桌面宽屏 + 旧版 pm/io 接口异常兼容 ==")
    page2 = ctx.new_page()
    page2.set_viewport_size({"width": 1000, "height": 1000})
    page2.on("console", lambda m: errors.append(f"console.{m.type}: {m.text}") if m.type == "error" else None)
    page2.add_init_script(KSU_SHIM)
    page2.add_init_script("window.ksu.pm = function(){ throw new Error('old pm api'); }; window.ksu.io = function(){ throw new Error('old io api'); };")
    page2.goto(f"http://127.0.0.1:{port}/index.html")
    page2.wait_for_function("document.getElementById('status-line').textContent.length > 6", timeout=15000)
    page2.screenshot(path=f"{OUT}/07-desktop.png", full_page=True)
    check(page2.text_content("#service-badge") == "服务运行中", "桌面宽屏加载完成，pm/io 抛错不影响 exec 与首页")
    page.set_viewport_size({"width": 320, "height": 700})
    page.evaluate("window.scrollTo(0, 0)")
    page.wait_for_timeout(200)
    check(page.evaluate("document.documentElement.scrollWidth <= window.innerWidth"), "320px 窄屏没有横向溢出")
    page.screenshot(path=f"{OUT}/08-narrow.png", full_page=True)

    print("== 11. v1.6 同名策略（覆盖/跳过）与六类分类 ==")
    page.set_viewport_size({"width": 412, "height": 915})
    page.evaluate("window.scrollTo(0, 0)")
    labels = page.evaluate("[...document.querySelectorAll('#conflict option')].map(o => o.textContent.trim())")
    check(len(labels) == 3 and labels[0].startswith("自动加编号") and "覆盖" in labels[1] and "跳过" in labels[2], f"同名处理三选项：{labels}")
    for cid in ("image", "video", "audio", "doc", "archive", "other"):
        check(page.locator(f"#cat-{cid}-enabled").count() == 1 and page.locator(f"#cat-{cid}-dest").count() == 1, f"{cid} 分类控件存在")
    check(page.is_disabled("#cat-image-dest"), "分类未启用时目标框禁用")

    # 覆盖：目标里已有同名旧文件
    page.uncheck("#apk-enabled")
    page.select_option("#conflict", "overwrite")
    os.makedirs(f"{DL}/模块", exist_ok=True)
    with open(f"{DL}/模块/Sortify_5.0.zip", "wb") as fh:
        fh.write(b"old target")
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('设置已保存')", timeout=15000)
    with open(f"{STATE}/config.json") as fh:
        cfg = json.load(fh)
    check(cfg["schema"] == 3 and cfg["conflict"] == "overwrite" and cfg["apkEnabled"] is False, f"覆盖模式已保存：schema={cfg['schema']} conflict={cfg['conflict']}")
    page.click("#btn-run")
    page.wait_for_function("document.getElementById('notice').textContent.includes('整理完成')", timeout=20000)
    check("整理 1 个" in page.text_content("#notice") and "覆盖 1 个" in page.text_content("#notice"), f"覆盖整理提示：{page.text_content('#notice')}")
    page.wait_for_selector("#last-result:not([hidden]) .item", timeout=15000)
    check("已覆盖 1" in page.text_content("#last-result"), f"结果区显示已覆盖统计：{page.text_content('#last-result')[:80]}")
    check("覆盖目标里的同名旧文件" in page.text_content("#last-result"), "结果条目说明已覆盖旧文件")
    page.screenshot(path=f"{OUT}/09-overwrite.png", full_page=True)
    page.click("#btn-undo")
    page.wait_for_function("document.getElementById('notice').textContent.includes('无法找回')", timeout=15000)
    check("恢复 1 个" in page.text_content("#notice") and "无法找回" in page.text_content("#notice"), f"覆盖后撤销提示：{page.text_content('#notice')[:90]}")
    page.click("#btn-release-all")
    page.wait_for_function("document.getElementById('notice').textContent.includes('已全部放行')", timeout=15000)

    # 跳过：目标已有同名文件时源文件不动
    with open(f"{DL}/模块/Sortify_5.0.zip", "wb") as fh:
        fh.write(b"keep target")
    page.select_option("#conflict", "skip")
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('设置已保存')", timeout=15000)
    page.click("#btn-run")
    page.wait_for_function("document.getElementById('notice').textContent.includes('整理完成')", timeout=20000)
    check("跳过 1 个" in page.text_content("#notice"), f"跳过整理提示：{page.text_content('#notice')}")
    check("已跳过 1" in page.text_content("#last-result"), "结果区显示已跳过统计")
    check(page.locator("#last-result .pill", has_text="已跳过").count() == 1, "结果条目状态为已跳过")
    check(open(f"{DL}/模块/Sortify_5.0.zip", "rb").read() == b"keep target" and os.path.exists(f"{DL}/sortify.zip"), "跳过时新旧文件都没动")
    page.screenshot(path=f"{OUT}/09b-skip.png", full_page=True)

    # 分类：图片 / 文档 / 压缩包（模块整理关闭，确认模块 zip 不被当压缩包）
    page.select_option("#conflict", "rename")
    page.uncheck("#module-enabled")
    page.click("#cat-box summary")
    page.check("#cat-image-enabled")
    check(not page.is_disabled("#cat-image-dest"), "勾选后分类目标框可用")
    page.fill("#cat-image-dest", f"{DL}/图片")
    page.fill("#cat-image-template", "{date}_{original}")
    page.check("#cat-doc-enabled")
    page.fill("#cat-doc-dest", f"{DL}/文档")
    page.fill("#cat-doc-template", "{original}")
    page.check("#cat-archive-enabled")
    page.fill("#cat-archive-dest", f"{DL}/压缩包")
    page.fill("#cat-archive-template", "{ext}-{name}")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('设置已保存')", timeout=15000)
    with open(f"{STATE}/config.json") as fh:
        cfg = json.load(fh)
    cats = {c["id"]: c for c in cfg["categories"]}
    check(cats["image"]["enabled"] and cats["image"]["dest"] == f"{DL}/图片" and cats["image"]["template"] == "{date}_{original}",
          f"图片分类保存：{cats['image']}")
    check(cats["video"]["enabled"] is False and cats["audio"]["enabled"] is False and cats["other"]["enabled"] is False, "未勾选分类保持关闭")
    shutil.copy2(os.path.join(TESTDATA, "helloworld.apk"), f"{DL}/照片.HEIC")
    import time as _time
    day = _time.strftime("%Y-%m-%d", _time.localtime(os.stat(f"{DL}/照片.HEIC").st_mtime))
    with open(f"{DL}/合同.pdf", "wb") as fh:
        fh.write(b"pdf-ish")
    import zipfile as _zip
    with _zip.ZipFile(f"{DL}/资料.zip", "w") as z:
        z.writestr("说明.txt", "普通压缩包")
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-run")
    page.wait_for_function("document.getElementById('notice').textContent.includes('整理完成')", timeout=20000)
    check("整理 3 个" in page.text_content("#notice"), f"分类整理提示：{page.text_content('#notice')}")
    check(os.path.exists(f"{DL}/图片/{day}_照片.HEIC"), f"图片按 {{date}} 命名：{sorted(os.listdir(f'{DL}/图片'))}")
    check(os.path.exists(f"{DL}/文档/合同.pdf") and os.path.exists(f"{DL}/压缩包/zip-资料.zip"), "文档与压缩包按分类落位")
    tags = page.evaluate("[...document.querySelectorAll('#last-result .tag')].map(t => t.textContent.trim())")
    check("图片" in tags and "文档" in tags and "压缩包" in tags, f"结果区标签区分类型：{tags}")
    check("已整理 3" in page.text_content("#last-result"), "结果区统计已整理 3 个")
    page.screenshot(path=f"{OUT}/09c-categories.png", full_page=True)

    print("== 12. v1.7 排除规则 / 日期子文件夹 / 整理通知 ==")
    page.evaluate("document.getElementById('cat-box').open = true")
    page.locator("details.advanced").nth(1).evaluate("el => el.open = true")
    page.wait_for_timeout(150)
    page.select_option("#cat-image-datefolders", "month")
    page.fill("#excludes", "*.part\n广告*.jpg")
    page.check("#notify")
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-save")
    page.wait_for_function("document.getElementById('notice').textContent.includes('设置已保存')", timeout=15000)
    with open(f"{STATE}/config.json") as fh:
        cfg = json.load(fh)
    cats = {c["id"]: c for c in cfg["categories"]}
    check(cfg["schema"] == 3 and cats["image"]["dateFolders"] == "month", f"v1.7 设置已保存：schema={cfg['schema']} folders={cats['image']['dateFolders']}")
    check(cfg["excludes"] == ["*.part", "广告*.jpg"] and cfg["notify"] is True, f"排除/通知保存：{cfg['excludes']} {cfg['notify']}")
    check(page.is_disabled("#cat-video-datefolders"), "未启用分类的日期下拉禁用")

    import time as _t
    month = _t.strftime("%Y-%m")
    shutil.copy2(os.path.join(TESTDATA, "helloworld.apk"), f"{DL}/正常.png")
    with open(f"{DL}/广告图.jpg", "wb") as fh:
        fh.write(b"ad")
    with open(f"{DL}/草稿.part", "wb") as fh:
        fh.write(b"part")
    page.evaluate("document.getElementById('notice').textContent = ''")
    page.click("#btn-run")
    page.wait_for_function("document.getElementById('notice').textContent.includes('整理完成')", timeout=20000)
    check("整理 1 个" in page.text_content("#notice"), f"排除后只整理 1 个：{page.text_content('#notice')}")
    files_month = os.listdir(f"{DL}/图片/{month}") if os.path.isdir(f"{DL}/图片/{month}") else []
    check(any(name.endswith("正常.png") for name in files_month), f"按年月落盘：{files_month}")
    check(os.path.exists(f"{DL}/广告图.jpg") and os.path.exists(f"{DL}/草稿.part"), "排除文件保持原位")
    page.screenshot(path=f"{OUT}/09d-v17.png", full_page=True)
    browser.close()

check(not errors, f"全程零 console error：{errors or '无'}")
check(len(dialogs) == 0, f"全程零原生弹窗：{dialogs or '无'}")
print(f"\n{'ALL PASSED' if not failures else 'FAILED'} ({checks} checks)")
if failures:
    for f in failures:
        print(" -", f)
    sys.exit(1)