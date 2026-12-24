import base64, json, os, shutil, subprocess
import sys
BIN = os.path.abspath(sys.argv[1] if len(sys.argv) > 1 else "/tmp/apksort-test")
# 在工程根目录运行：python3 tools/upgrade_test.py [v1.9 二进制路径]
os.chdir(os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
ROOT="/tmp/apksort-upgrade"; STATE=f"{ROOT}/state"; SD=f"{ROOT}/sdcard"; DL=f"{SD}/Download"; MOD=f"{ROOT}/module"
# 用 v1.8 的配置/历史/保护文件格式，验证升级到 v1.9 后数据不丢、旧接口仍可用
shutil.rmtree(ROOT, ignore_errors=True)
os.makedirs(STATE); os.makedirs(DL+"/应用"); os.makedirs(DL+"/模块"); os.makedirs(MOD)
FAILS=[]
def check(c,m):
    print(("  ok   " if c else "  FAIL ")+m)
    if not c: FAILS.append(m)
def req(payload):
    raw=base64.b64encode(json.dumps(payload,ensure_ascii=False).encode()).decode()
    p=subprocess.run([BIN,"--state",STATE,"--storage",SD,"--module",MOD,"request",raw],capture_output=True,text=True)
    try: return json.loads(p.stdout)
    except Exception: return {"ok":False,"raw":p.stdout,"err":p.stderr}

# v1.8 写入的配置：没有 v1.9 新增的递归、空目录清理和大小过滤字段
cfg18={"schema":3,"autoSort":True,"intervalSeconds":5,"settleSeconds":10,
 "source":DL,"apkEnabled":True,"apkDest":DL+"/应用","apkTemplate":"{name}_v{version}",
 "moduleEnabled":True,"moduleDest":DL+"/模块","moduleTemplate":"{name}_{version}",
 "conflict":"rename","dedupe":True,"dateFolders":True,"notify":True,
 "excludes":["临时备份*","*.crdownload"],
 "categories":[{"id":k,"enabled":(k=="image"),"dest":DL+"/"+k,"template":"{original}","dateFolders":("month" if k=="image" else "")} for k in ["image","video","audio","doc","archive","other"]]}
json.dump(cfg18,open(f"{STATE}/config.json","w"),ensure_ascii=False,indent=2)
# v1.8 的历史：一条已整理记录，文件还在目标目录，summary 没有 removedDirs
src=DL+"/helloworld.apk"; dst=DL+"/应用/HelloWorld_v1.0.apk"
shutil.copy2("testdata/helloworld.apk",dst)
st=os.stat(dst)
hist={"runs":[{"id":"run-1700000000","trigger":"auto","startedAt":1700000000,"finishedAt":1700000001,"undone":False,
 "summary":{"candidates":1,"moved":1,"deduped":0,"skipped":0,"failed":0,"overwritten":0},
 "items":[{"source":src,"fileName":"helloworld.apk","type":"apk","status":"moved","dest":dst,"size":st.st_size}]}]}
json.dump(hist,open(f"{STATE}/history.json","w"),ensure_ascii=False,indent=2)
json.dump([],open(f"{STATE}/holds.json","w"))

s=req({"command":"snapshot"})
print("   snapshot:", json.dumps(s,ensure_ascii=False)[:300] if not s.get("ok") else "ok", flush=True)
check(s.get("ok") and s["data"]["settings"]["apkTemplate"]=="{name}_v{version}", "v1.8 配置原样读取")
check(s["data"]["settings"]["excludes"]==cfg18["excludes"], "v1.8 排除规则保留")
cats={c["id"]:c for c in s["data"]["settings"]["categories"]}
check(cats["image"]["dateFolders"]=="month" and cats["image"]["enabled"] is True and s["data"]["settings"].get("notify") is True, "v1.8 日期目录与通知保留")
settings=s["data"]["settings"]
check(settings.get("recursive") is False and settings.get("cleanupEmptyDirs") is False, "升级默认不启用递归和空目录清理")
check(settings.get("minSizeMB")==0 and settings.get("maxSizeMB")==0, "升级默认不限制文件大小")
hist_view=s["data"]["history"]
hist_runs=hist_view["runs"] if isinstance(hist_view,dict) else hist_view
check(len(hist_runs)==1, "v1.8 历史记录可见")
check(s["data"]["version"]=="1.9", "运行版本为 v1.9")

b=req({"command":"backup.export"})
bk=b.get("data",{}).get("backup",{})
bh=bk.get("history",{})
bh_runs=bh["runs"] if isinstance(bh,dict) else bh
check(b.get("ok") and bh_runs and bh_runs[0]["id"]=="run-1700000000", "旧历史可导出备份")

# 旧版 WebUI 的撤销请求：不带 runId
u=req({"command":"undo"})
print("   undo resp:", json.dumps(u,ensure_ascii=False)[:300], flush=True)
ud=u.get("data",{}).get("result",u.get("data",{}))
check(u.get("ok") and (ud.get("restored")==1 or ud.get("undoRestored")==1), "旧版撤销接口兼容")
check(os.path.exists(src) and not os.path.exists(dst), "旧历史文件已恢复")
h=json.load(open(f"{STATE}/history.json"))
check(h["runs"][0].get("undone") is True, "旧记录撤销状态正确")

# 撤销保护文件为旧格式（含 size/mtime）时仍能识别
json.dump([{"path":src,"size":st.st_size,"mtime":st.st_mtime_ns,"time":1700000002}],open(f"{STATE}/holds.json","w"))
s2=req({"command":"snapshot"})
check(s2.get("ok") and len(s2["data"]["holds"])==1, "旧版撤销保护文件兼容")
print("\nUPGRADE FAILED" if FAILS else "\nUPGRADE ALL PASSED")
