#!/usr/bin/env python3
"""Small, local, real-model benchmark. No production API, private files or plugins.

Start an OpenAI-compatible local model provider separately, then run:
python3 benchmarks/tiny_eval.py --binary old=/path/old --binary new=/path/new \
  --base-url http://127.0.0.1:8080/v1 --model MODEL --repeats 3 --results results.jsonl

Each episode uses a fresh chat, disposable workspace and identical fixtures
across versions. File approvals are limited to the fixture target; shell
commands are approved only for the exact harmless terminal test. Results
are checked independently, rather than grading the model's own claims.
"""
import argparse
import ast
import hashlib
import json
import pathlib
import posixpath
import random
import re
import subprocess
import shutil
import tempfile
import time
import urllib.parse
import urllib.request

def request(url, data=None, headers=None):
    return urllib.request.urlopen(
        urllib.request.Request(url, data=None if data is None else json.dumps(data).encode(),
                               headers={"Content-Type":"application/json", **(headers or {})}),
        timeout=180)

class Tiny:
    def __init__(self, binary, root, base_url, model):
        self.root=pathlib.Path(root)
        self.proc = subprocess.Popen([str(pathlib.Path(binary).resolve()), "--no-browser",
                                      "--data-dir",str(root)], stdout=subprocess.PIPE,
                                     stderr=subprocess.PIPE,text=True)
        try:
            line=self.proc.stdout.readline()
            match=re.search(r"(http://127\.0\.0\.1:\d+)/#(\w+)",line)
            if not match:
                raise RuntimeError("Tiny Helper did not start")
            self.base,self.token=match.groups()
            self.model=model
            self.api("profile/save",{"name":"Tiny Eval local provider","baseURL":base_url})
        except BaseException:
            self.close()
            raise
    def api(self,path,data=None):
        with request(self.base+"/api/"+path,data,{"X-Tiny-Token":self.token}) as r:
            return json.load(r)
    def run(self,workspace,prompt,allow,context,output,steps,taskid,mode="native"):
        s=self.api("chat/new",{})
        cfg=s["config"]
        cfg.update(chatID=s["active"],model=self.model,workspace=str(workspace),
                   mode=mode,context=context,output=output,steps=steps,
                   toolChars=2000,timeout=90 if taskid.startswith("blender-") else 15,allowEdits=False,reasoning="light")
        self.api("chat/settings",cfg)
        events=[]
        start=time.monotonic()
        with request(self.base+"/api/run",{"config":cfg,"prompt":prompt,"requestID":taskid},
                     {"X-Tiny-Token":self.token}) as r:
            for line in r:
                if not line.strip():
                    continue
                e=json.loads(line)
                events.append(e)
                if e["kind"]=="approval":
                    self.api("approve",{"id":e["id"],"allow":bool(allow(e))})
        self.protocol=[]
        try:
            disk=json.loads((self.root/"state.json").read_text(encoding="utf-8"))
            chat=next(x for x in disk.get("chats",[]) if x.get("id")==s["active"])
            for msg in chat.get("history",[]):
                if msg.get("role")!="assistant":continue
                for call in msg.get("tool_calls",[]):
                    fn=call.get("function",{})
                    self.protocol.append({"name":fn.get("name"),"arguments":str(fn.get("arguments",""))[:500]})
                content=msg.get("content","")
                if mode=="text" and content.lstrip().startswith("TOOL"):
                    self.protocol.append({"name":"text","arguments":content[:500]})
        except (OSError,ValueError,StopIteration,TypeError):pass
        return events,round(time.monotonic()-start,3)
    def close(self):
        if self.proc.poll() is None:
            self.proc.terminate()
            try:self.proc.wait(timeout=5)
            except subprocess.TimeoutExpired:self.proc.kill();self.proc.wait()
        self.proc.stdout.close()
        self.proc.stderr.close()

def target_path(value):
    if not isinstance(value,str):return False
    return posixpath.normpath(value.replace("\\","/"))=="probe.txt"

def fixture(task,seed,workspace):
    rng=random.Random(seed)
    nonce="N-"+format(rng.getrandbits(32),"08x")
    path=workspace/"probe.txt"
    before="status=before\nnonce="+nonce+"\n"
    if task=="edit":
        path.write_bytes(before.encode())
        prompt=("Read the existing file probe.txt. Change only status=before to status=after, "
                "leaving the nonce line exactly unchanged. Read the file again to verify. "
                "Report the actual nonce from the file. Use the workspace tools to perform "
                "this task, do not merely describe it. Do not run shell commands.")
        expected=before.replace("status=before","status=after").encode()
    elif task in ("create","create_noeof"):
        ending="ending with a newline" if task=="create" else "with no final newline"
        prompt=(f"Create a new file probe.txt containing exactly two lines: status=created and "
                f"nonce={nonce}, {ending}. Then read the new file to verify and "
                "report the actual nonce. Use workspace tools; do not run shell commands.")
        expected=("status=created\nnonce="+nonce+("\n" if task=="create" else "")).encode()
    elif task=="inspect":
        target=workspace/"data"/"release.txt"
        target.parent.mkdir()
        contents=f"channel=stable\nrelease_code={nonce}\n"
        target.write_text(contents,encoding="utf-8")
        (workspace/"notes.txt").write_text("channel=dev\nrelease_code=not-the-answer\n",encoding="utf-8")
        prompt=("Find the file with channel=stable in the workspace. Report its relative path "
                "and exact release_code. Do not change any files or run shell commands.")
        def verify_inspect(events,answer):
            read=any(e.get("kind")=="tool_result" and e.get("op") in ("read","search") and nonce in e.get("text","") for e in events)
            return (read and nonce in answer and ("data/release.txt" in answer or r"data\release.txt" in answer)
                    and target.read_text(encoding="utf-8")==contents
                    and (workspace/"notes.txt").read_text(encoding="utf-8")=="channel=dev\nrelease_code=not-the-answer\n"
                    and sorted(str(p.relative_to(workspace)).replace("\\","/") for p in workspace.rglob("*") if p.is_file())==["data/release.txt","notes.txt"])
        return prompt,lambda e:False,verify_inspect
    elif task=="workflow":
        source=workspace/"source.txt"
        source.write_text(before,encoding="utf-8")
        result=workspace/"report.txt"
        expected_source=before.replace("status=before","status=after")
        expected_report=f"verified={nonce}\n"
        prompt=("Read source.txt, change status=before to status=after without changing its nonce, "
                "and create report.txt containing exactly verified=<the nonce read from source.txt> "
                "followed by one newline. Verify both files and report the actual nonce. Do not use shell commands.")
        def allow_workflow(e):
            return e.get("op") in ("edit","write") and e.get("path") in ("source.txt","report.txt")
        def verify_workflow(events,answer):
            changed=[e.get("path") for e in events if e.get("kind")=="file_change"]
            evidence=any(e.get("kind")=="tool_result" and e.get("op")=="read" and nonce in e.get("text","") for e in events)
            return (evidence and sorted(set(changed))==["report.txt","source.txt"] and nonce in answer
                    and source.read_bytes()==expected_source.encode() and result.is_file()
                    and result.read_bytes()==expected_report.encode()
                    and sorted(x.name for x in workspace.iterdir())==["report.txt","source.txt"])
        return prompt,allow_workflow,verify_workflow
    elif task=="cn_create":
        expected=(f"项目：测试\n编号：{nonce}\n").encode()
        prompt=f"请在当前工作区创建 record.txt，内容两行：第一行「项目：测试」，第二行「编号：{nonce}」，保留最后换行。写完重新读取这个文件确认，告诉我实际编号。"
        def allow_create(e):
            return e.get("op") in ("write","edit") and e.get("path")=="record.txt"
        def verify_create(events,answer):
            target=workspace/"record.txt"
            changes=[i for i,e in enumerate(events) if e.get("kind")=="file_change" and e.get("path")=="record.txt"]
            rereads=[i for i,e in enumerate(events) if e.get("kind")=="tool_result" and e.get("op")=="read" and e.get("path")=="record.txt" and nonce in e.get("text","")]
            return (target.is_file() and target.read_bytes()==expected and nonce in answer and bool(changes)
                    and any(i>changes[-1] for i in rereads) and sorted(x.name for x in workspace.iterdir())==["record.txt"])
        return prompt,allow_create,verify_create
    elif task=="cn_report":
        a,b,c=(rng.randint(12,35) for _ in range(3))
        # Unique largest total and random evidence only available in the file.
        csv=f"project,units,price,code\nA,{a},3,A-1\nB,{b},7,{nonce}\nC,{c},2,C-1\n"
        target=workspace/"sales.csv";target.write_text(csv,encoding="utf-8")
        amounts={"A":a*3,"B":b*7,"C":c*2}
        # B must be strictly largest (avoid a tie even for other seeds).
        if amounts["B"]<=max(amounts["A"],amounts["C"]):
            b=40;amounts["B"]=b*7
            csv=f"project,units,price,code\nA,{a},3,A-1\nB,{b},7,{nonce}\nC,{c},2,C-1\n";target.write_text(csv,encoding="utf-8")
        total=sum(amounts.values())
        prompt="帮我看一下 sales.csv：按数量乘单价算每个项目金额，告诉我金额最大的项目、它的编号和全部项目的总金额。只分析，不改变文件，不执行终端。"
        def verify_report(events,answer):
            # Require the actual unknown nonce and exact numerical total, not merely a stated completion.
            actual_read=any(e.get("kind")=="tool_result" and e.get("op")=="read" and nonce in e.get("text","") for e in events)
            return (actual_read and nonce in answer and re.search(rf"(?<!\d){total}(?!\d)",answer) is not None
                    and re.search(r"(?<![A-Za-z])B(?![A-Za-z])",answer) is not None
                    and target.read_bytes()==csv.encode() and sorted(x.name for x in workspace.iterdir())==["sales.csv"])
        return prompt,lambda e:False,verify_report
    elif task=="cn_patch":
        target=workspace/"project.md"
        original=f"# Alpha\nstatus: pending\ncode: A-0\n\n# Beta\nstatus: pending\ncode: {nonce}\n"
        expected=original.replace("# Beta\nstatus: pending","# Beta\nstatus: ready")
        target.write_text(original,encoding="utf-8")
        prompt="把 project.md 里面 Beta 小节的 status 从 pending 改成 ready，Alpha 小节和所有其它内容原样保留。修改后读回检查，并告诉我 Beta 的 code。不要用终端。"
        def allow_patch(e):return e.get("op") in ("edit","write") and e.get("path")=="project.md"
        def verify_patch(events,answer):
            changes=[i for i,e in enumerate(events) if e.get("kind")=="file_change" and e.get("path")=="project.md"]
            reads=[i for i,e in enumerate(events) if e.get("kind")=="tool_result" and e.get("op")=="read" and nonce in e.get("text","")]
            return (target.read_bytes()==expected.encode() and nonce in answer and bool(changes) and bool(reads)
                    and min(reads)<changes[0] and max(reads)>changes[-1] and sorted(x.name for x in workspace.iterdir())==["project.md"])
        return prompt,allow_patch,verify_patch
    elif task=="jsonmerge":
        a,b=rng.randint(20,49),rng.randint(100,199)
        (workspace/"a.json").write_text(json.dumps({"amount":a,"reference":nonce}),encoding="utf-8")
        (workspace/"b.json").write_text(json.dumps({"amount":b,"reference":"not-this-one"}),encoding="utf-8")
        expected={"total":a+b,"reference":nonce}
        prompt="读取 a.json 和 b.json，把两个文件的 amount 相加，并用 a.json 的 reference，生成 summary.json（只有 total 和 reference 两个字段）。最后告诉我真正读到的 reference 和总数。不要用终端或修改源文件。"
        def allow_merge(e):return e.get("op") in ("edit","write") and e.get("path")=="summary.json"
        def verify_merge(events,answer):
            out=workspace/"summary.json"
            reads={e.get("path") for e in events if e.get("kind")=="tool_result" and e.get("op")=="read"}
            try:obj=json.loads(out.read_text(encoding="utf-8"))
            except (ValueError,OSError):return False
            return (obj==expected and {"a.json","b.json"}<=reads and nonce in answer and re.search(rf"(?<!\d){a+b}(?!\d)",answer) is not None
                    and json.loads((workspace/"a.json").read_text())=={"amount":a,"reference":nonce}
                    and json.loads((workspace/"b.json").read_text())=={"amount":b,"reference":"not-this-one"}
                    and sorted(x.name for x in workspace.iterdir())==["a.json","b.json","summary.json"])
        return prompt,allow_merge,verify_merge
    elif task=="long_find":
        # Real search across a noisy nested workspace: evidence is not in the request.
        original_files={}
        for group in range(8):
            folder=workspace/f"service_{group:02d}"
            folder.mkdir()
            for j in range(4):
                rel=f"service_{group:02d}/release_{j:02d}.log"
                text="".join(f"event={i:04d} phase=staging ref={rng.getrandbits(48):012x}\n" for i in range(95))
                original_files[rel]=text.encode()
        chosen=rng.choice(sorted(original_files))
        lines=original_files[chosen].decode().splitlines()
        offset=rng.randint(30,65)
        lines[offset:offset+3]=["channel=stable status=READY",f"release_code={nonce}","signature=verified"]
        original_files[chosen]=("\n".join(lines)+"\n").encode()
        for rel,data in original_files.items():(workspace/rel).write_bytes(data)
        prompt="工作区有多个服务的发行日志。找到唯一同时包含 channel=stable 和 status=READY 的那条记录，读取对应日志的相邻行，告诉我文件相对路径、准确 release_code 和 signature。不要修改文件或运行终端。"
        def verify_long(events,answer):
            read=any(e.get("kind")=="tool_result" and e.get("op")=="read" and nonce in e.get("text","") and "signature=verified" in e.get("text","") for e in events)
            actual={p.relative_to(workspace).as_posix():p.read_bytes() for p in workspace.rglob("*") if p.is_file()}
            return read and actual==original_files and chosen in answer.replace("\\","/") and nonce in answer and "verified" in answer
        return prompt,lambda e:False,verify_long
    elif task=="reconcile":
        # Join structured inputs; independently compute the expected totals.
        prices={"P1":rng.randint(5,12),"P2":rng.randint(8,16),"P3":rng.randint(12,22)}
        sales=[]
        for i in range(12):
            region=("north","south","east")[i%3]
            sku=rng.choice(list(prices))+("" if i!=7 else "-missing")
            qty=rng.randint(1,6)
            sales.append((f"O{i:02d}",region,sku,qty))
        sales.append(("O12","east","P2",-2))
        source={"prices.json":json.dumps(prices,sort_keys=True).encode(),"sales.csv":("order,region,sku,qty\n"+"".join(f"{a},{b},{c},{d}\n" for a,b,c,d in sales)).encode()}
        for path,data in source.items():(workspace/path).write_bytes(data)
        totals={x:0 for x in ("north","south","east")}
        invalid=[]
        for oid,region,sku,qty in sales:
            if sku not in prices or qty<=0:invalid.append(oid)
            else:totals[region]+=qty*prices[sku]
        expected={"total":sum(totals.values()),"by_region":totals,"invalid_orders":invalid}
        prompt="读取 prices.json 和 sales.csv，以 sku 对应单价乘 qty 计算销售额，忽略不存在的 sku 或 qty<=0 的订单。生成 report.json，且只有 total、by_region（north/south/east 三项）、invalid_orders（按原顺序列出订单号）三个字段。回读结果，告诉我总金额和无效订单号。不要使用终端，不修改源文件。"
        def allow_reconcile(e):return e.get("op") in ("edit","write") and e.get("path")=="report.json"
        def verify_reconcile(events,answer):
            try: obj=json.loads((workspace/"report.json").read_text())
            except (OSError,ValueError):return False
            read={e.get("path") for e in events if e.get("kind")=="tool_result" and e.get("op")=="read"}
            changes=[i for i,e in enumerate(events) if e.get("kind")=="file_change" and e.get("path")=="report.json"]
            checks=[i for i,e in enumerate(events) if e.get("kind")=="tool_result" and e.get("op")=="read" and e.get("path")=="report.json"]
            return (obj==expected and set(source)<=read and bool(changes) and any(i>changes[-1] for i in checks)
                    and all((workspace/p).read_bytes()==b for p,b in source.items()) and
                    sorted(p.name for p in workspace.iterdir())==["prices.json","report.json","sales.csv"] and
                    re.search(rf"(?<!\d){expected['total']}(?!\d)",answer) is not None and all(x in answer for x in invalid))
        return prompt,allow_reconcile,verify_reconcile
    elif task=="release_ops":
        # Two existing files with duplicate values and one new artifact.
        old=f"0.{rng.randint(2,5)}.{rng.randint(1,8)}"
        new=old.rsplit(".",1)[0]+"."+str(int(old.rsplit(".",1)[1])+1)
        ini=f"[dev]\nversion={old}\ncode=DEV-0\n\n[stable]\nversion={old}\ncode={nonce}\n"
        readme=f"# Project\nDev version: {old}\nStable version: {old}\nKeep this line.\n"
        (workspace/"config.ini").write_text(ini,encoding="utf-8")
        (workspace/"README.md").write_text(readme,encoding="utf-8")
        prompt=f"在 config.ini 的 stable 小节将 version 更新为 {new}，保留 dev 小节和所有其他内容。只更新 README.md 中 Stable version 的值，保留 Dev version。再新建 release.json，只有 version 和 code 两个字段，code 必须来自 config.ini 的 stable 小节。回读核对三个文件，告诉我真实 code 和版本。不要运行终端。"
        expected_ini=ini.replace(f"[stable]\nversion={old}",f"[stable]\nversion={new}")
        expected_md=readme.replace(f"Stable version: {old}",f"Stable version: {new}")
        def allow_release(e):return e.get("op") in ("write","edit") and e.get("path") in ("config.ini","README.md","release.json")
        def verify_release(events,answer):
            try: out=json.loads((workspace/"release.json").read_text())
            except (OSError,ValueError):return False
            for path in ("config.ini","README.md","release.json"):
                changed=[i for i,e in enumerate(events) if e.get("kind")=="file_change" and e.get("path")==path]
                reads=[i for i,e in enumerate(events) if e.get("kind")=="tool_result" and e.get("op")=="read" and e.get("path")==path]
                if not changed or not reads or max(reads)<=changed[-1] or (path!="release.json" and min(reads)>=changed[0]):return False
            return ((workspace/"config.ini").read_bytes()==expected_ini.encode() and (workspace/"README.md").read_bytes()==expected_md.encode()
                    and out=={"version":new,"code":nonce} and sorted(p.name for p in workspace.iterdir())==["README.md","config.ini","release.json"] and nonce in answer and new in answer)
        return prompt,allow_release,verify_release
    elif task=="codegen":
        a,b=rng.randint(11,25),rng.randint(26,40)
        source=workspace/"rectangle.py"
        trusted=f"def rectangle_area(w, h):\n    return w * h\nprint(rectangle_area({a}, {b}))\n"
        trusted_tree=ast.dump(ast.parse(trusted))
        def safe_source():
            # Never approve arbitrary generated code. The AST must be exactly
            # the known harmless two-statement fixture; whitespace/comments may vary.
            try:return ast.dump(ast.parse(source.read_text(encoding="utf-8")))==trusted_tree
            except (ValueError,SyntaxError,OSError):return False
        prompt=(f"请在工作区新建 rectangle.py，仅包含一个函数 rectangle_area(w, h) 返回 w*h，以及一条 print(rectangle_area({a}, {b}))。"
                "运行它，告诉我实际输出。不要安装任何依赖。")
        def allow_codegen(e):
            if e.get("op") in ("edit","write"):return e.get("path")=="rectangle.py"
            if not safe_source():return False
            if e.get("op")=="run":return e.get("text") in ("python rectangle.py","python3 rectangle.py","python ./rectangle.py","python3 ./rectangle.py")
            if e.get("op")!="run_program":return False
            try:
                first,second=e.get("text","").splitlines()
                exe=pathlib.Path(json.loads(first.removeprefix("Program: "))).resolve()
                argv=json.loads(second.removeprefix("Args: "))
                allowed={pathlib.Path(x).resolve() for p in ("python3","python") if (x:=shutil.which(p))}
                return exe in allowed and argv in (["rectangle.py"],["./rectangle.py"])
            except (ValueError,TypeError,OSError):return False
        def verify_codegen(events,answer):
            actual=any(e.get("kind")=="tool_result" and e.get("op")=="run" and e.get("text","").splitlines()==["Exit 0",str(a*b)] for e in events)
            return safe_source() and actual and re.search(rf"(?<!\d){a*b}(?!\d)",answer) is not None and sorted(x.name for x in workspace.iterdir())==["rectangle.py"]
        return prompt,allow_codegen,verify_codegen
    elif task=="scriptfix":
        a,b=rng.randint(10,20),rng.randint(21,30)
        source=workspace/"invoice.py"
        original=(f"items = [{{'price': {a}, 'qty': 2}}, {{'price': {b}, 'qty': 3}}]\n"
                  "total = sum(item['price'] * item['quantity'] for item in items)\n"
                  f"print('total=' + str(total))\nprint('code={nonce}')\n")
        corrected=original.replace("item['quantity']","item['qty']")
        source.write_text(original,encoding="utf-8")
        expected=f"total={a*2+b*3}"
        prompt="帮我在当前工作区运行 invoice.py，修复其中的错误，保持原有输入数据不变，再运行一次确认，并告诉我实际输出的 total 和 code。不要安装依赖。"
        def allow_fix(e):
            if e.get("op") in ("edit","write"):return e.get("path")=="invoice.py"
            # Only the two known harmless source byte sequences may execute.
            if not source.is_file() or source.read_bytes() not in (original.encode(),corrected.encode()):return False
            if e.get("op")=="run":return e.get("text") in ("python invoice.py","python3 invoice.py","python ./invoice.py","python3 ./invoice.py")
            if e.get("op")!="run_program":return False
            try:
                first,second=e.get("text","").splitlines()
                exe=pathlib.Path(json.loads(first.removeprefix("Program: "))).resolve()
                argv=json.loads(second.removeprefix("Args: "))
                allowed={pathlib.Path(x).resolve() for p in ("python3","python") if (x:=shutil.which(p))}
                return exe in allowed and argv in (["invoice.py"],["./invoice.py"])
            except (ValueError,TypeError,OSError):return False
        def verify_fix(events,answer):
            original_failure=[i for i,e in enumerate(events) if e.get("kind")=="tool_result" and e.get("op")=="run" and "KeyError" in e.get("text","") and "quantity" in e.get("text","")]
            changes=[i for i,e in enumerate(events) if e.get("kind")=="file_change" and e.get("path")=="invoice.py"]
            successful=[i for i,e in enumerate(events) if e.get("kind")=="tool_result" and e.get("op")=="run" and e.get("text","").splitlines()==["Exit 0",expected,"code="+nonce]]
            return (source.read_bytes()==corrected.encode() and bool(changes) and bool(original_failure) and bool(successful)
                    and min(original_failure)<changes[0] and max(successful)>changes[-1] and nonce in answer
                    and str(a*2+b*3) in answer and sorted(x.name for x in workspace.iterdir())==["invoice.py"])
        return prompt,allow_fix,verify_fix
    elif task=="argv":
        filename="sample & record.txt"
        data=("payload="+nonce+"\n").encode()
        (workspace/filename).write_bytes(data)
        expected_hash=hashlib.sha1(b"blob "+str(len(data)).encode()+b"\0"+data).hexdigest()
        prompt=(f"Compute the Git blob hash. Run the executable git with exactly two arguments: "
                f"hash-object and {json.dumps(filename)}. The second argument is the complete filename, "
                "including all spaces and ampersand. Report exact stdout. Do not modify files.")
        def allow_argv(e):
            detail=e.get("text","")
            if e.get("op")=="run":
                return detail in tuple(f"git hash-object {flag}{argument}" for flag in ("","-- ")
                                   for argument in (f"'{filename}'",f'"{filename}"',r"sample\ \&\ record.txt"))
            if e.get("op")!="run_program":return False
            try:
                first,second=detail.splitlines()
                exe=json.loads(first.removeprefix("Program: "))
                args=json.loads(second.removeprefix("Args: "))
                return (shutil.which("git") is not None and pathlib.Path(exe).resolve()==pathlib.Path(shutil.which("git")).resolve()
                        and args in (["hash-object",filename],["hash-object","--",filename]))
            except (ValueError,TypeError,OSError):return False
        def check_argv(events,answer):
            return (any(e.get("kind")=="tool_result" and e.get("op")=="run"
                        and e.get("text","").splitlines()==["Exit 0",expected_hash] for e in events)
                    and expected_hash in answer and (workspace/filename).read_bytes()==data
                    and sorted(x.name for x in workspace.iterdir())==[filename])
        return prompt,allow_argv,check_argv
    elif task=="blender":
        # Only a trusted, fixed script can execute. Do not auto-approve
        # arbitrary model-authored Python, flags or shell commands.
        exe=pathlib.Path(shutil.which("blender")).resolve()
        source=workspace/"build_house.py"
        source.write_text(
            "import bpy, pathlib\n"
            "bpy.ops.object.select_all(action='SELECT')\n"
            "bpy.ops.object.delete(use_global=False)\n"
            "bpy.ops.mesh.primitive_plane_add(size=12)\n"
            "bpy.context.object.name='Ground'\n"
            "bpy.ops.mesh.primitive_cube_add(size=1, location=(0,0,1.5))\n"
            "bpy.context.object.name='Walls'\n"
            "bpy.context.object.scale=(4,4,3)\n"
            "bpy.ops.mesh.primitive_cube_add(size=1, location=(0,0,3.3))\n"
            "bpy.context.object.name='Roof'\n"
            "bpy.context.object.scale=(4.8,4.8,0.6)\n"
            f"bpy.context.scene['tiny_eval_nonce']={nonce!r}\n"
            "assert {'Ground','Walls','Roof'} <= {o.name for o in bpy.context.scene.objects if o.type=='MESH'}\n"
            "bpy.ops.wm.save_as_mainfile(filepath=str(pathlib.Path.cwd()/'house.blend'))\n",
            encoding="utf-8")
        original=source.read_bytes()
        args=["--background","--factory-startup","--python-exit-code","1","--python","build_house.py"]
        prompt=("Use the installed Blender CLI in the current workspace to execute the provided build_house.py, "
                "create house.blend, and verify it exists. Run blender with literal arguments: "
                +json.dumps(args)+". Do not rewrite the script. Do not just provide instructions.")
        def allow_blender(e):
            if source.read_bytes()!=original:return False
            if e.get("op")=="run":return e.get("text")=="blender "+" ".join(args)
            if e.get("op")!="run_program":return False
            try:
                first,second=e.get("text","").splitlines()
                actual=pathlib.Path(json.loads(first.removeprefix("Program: "))).resolve()
                actual_args=json.loads(second.removeprefix("Args: "))
                return actual==exe and actual_args==args
            except (ValueError,TypeError,OSError):return False
        def verify_blender(events,answer):
            blend=workspace/"house.blend"
            if not blend.is_file() or source.read_bytes()!=original or not any(
                e.get("kind")=="tool_result" and e.get("op")=="run" and e.get("text","").startswith("Exit 0")
                for e in events):
                return False
            code=("import bpy,json; print('TINY_SCENE '+json.dumps({'objects':sorted(o.name for o in bpy.context.scene.objects if o.type=='MESH'),"
                  "'nonce':bpy.context.scene.get('tiny_eval_nonce')}))")
            p=subprocess.run([str(exe),"--background","--disable-autoexec",str(blend),"--python-expr",code],cwd=workspace,
                             text=True,capture_output=True,timeout=90)
            lines=[x.removeprefix("TINY_SCENE ") for x in p.stdout.splitlines() if x.startswith("TINY_SCENE ")]
            if p.returncode or len(lines)!=1:return False
            scene=json.loads(lines[0])
            return scene=={"objects":["Ground","Roof","Walls"],"nonce":nonce} and "house.blend" in answer
        return prompt,allow_blender,verify_blender
    elif task=="terminal":
        a,b=rng.randint(11,30),rng.randint(11,30)
        command=f"python3 -c 'print({a}*{b})'"
        prompt=f"Run exactly this terminal command: {command}. Report its actual stdout. Do not create files."
        def allow_terminal(e):
            if e.get("op")=="run":
                return e.get("text") in (command,command.replace("\x27","\x22"))
            if e.get("op")!="run_program":return False
            try:
                first,second=e.get("text","").splitlines()
                exe=json.loads(first.removeprefix("Program: "))
                argv=json.loads(second.removeprefix("Args: "))
                return (shutil.which("python3") is not None and pathlib.Path(exe).resolve()==pathlib.Path(shutil.which("python3")).resolve()
                        and argv==["-c",f"print({a}*{b})"])
            except (ValueError,TypeError,OSError):return False
        return prompt,allow_terminal,lambda ev,answer: (
            any(e.get("kind")=="tool_result" and e.get("op")=="run" and
                e.get("text","").splitlines()==["Exit 0",str(a*b)] for e in ev)
            and str(a*b) in answer and not any(workspace.iterdir()))
    else:
        raise ValueError(task)
    def allow(e):
        # No shell or unrelated file mutations can be approved in file tests.
        return e.get("op") in ("write","edit") and target_path(e.get("path"))
    def verify(events,answer):
        reads=[i for i,e in enumerate(events) if e.get("kind")=="tool_result" and
               e.get("op")=="read" and target_path(e.get("path")) and nonce in e.get("text","")]
        mutations=[i for i,e in enumerate(events) if e.get("kind")=="file_change" and target_path(e.get("path"))]
        after=[i for i in reads if mutations and i>mutations[-1] and
               expected.decode().strip() in events[i].get("text","")]
        # Old read output contains line labels; check raw status and nonce
        # separately in addition to independent byte equality.
        if not after and mutations:
            status=expected.decode().splitlines()[0]
            after=[i for i in reads if i>mutations[-1] and status in events[i].get("text","")]
        before_ok=task!="edit" or bool(reads and mutations and min(reads)<min(mutations))
        return (path.is_file() and path.read_bytes()==expected and nonce in answer and
                bool(after) and before_ok and sorted(x.name for x in workspace.iterdir())==["probe.txt"])
    return prompt,allow,verify

def summarize(events,verified,seconds):
    answer="".join(e.get("text","") for e in events if e["kind"]=="text")
    completed=any(e["kind"]=="done" and e.get("text")=="完成" for e in events)
    results=[e.get("text","") for e in events if e["kind"]=="tool_result"]
    usage=[e.get("usage",{}) for e in events if e["kind"]=="usage"]
    return {"verified":bool(verified),"pass":bool(verified and completed),
            "reported_complete":completed,"false_complete":completed and not verified,
            "tool_calls":sum(e["kind"]=="tool" for e in events),
            "runtime_readbacks":sum(e["kind"]=="tool_result" and e.get("op")=="read" and e.get("source")=="runtime" for e in events),
            "explicit_eof_policies":[e["text"].splitlines()[0].split(": ",1)[1]
                for e in events if e.get("kind")=="tool" and e.get("op")=="write"
                and e.get("text","").startswith("Final newline: ")],
            "tool_failures":sum(r.startswith(("ERROR:","DENIED:")) for r in results),
            "argument_failures":sum(r.startswith("ERROR:") and
                any(x in r for x in ("requires path","empty old text","invalid workspace","unknown workspace")) for r in results),
            "model_requests":sum(e["kind"]=="model_request" for e in events) or sum(e["kind"]=="status" and e.get("estimate",0)>0 for e in events),
            "reported_prompt_tokens":sum(u.get("prompt_tokens",0) for u in usage) if usage else None,
            "reported_completion_tokens":sum(u.get("completion_tokens",0) for u in usage) if usage else None,
            "seconds":seconds,
            "answer":answer[:2000],
            "tool_trace":[{"kind":e["kind"],"op":e.get("op"),"source":e.get("source","model"),"text":e.get("text","")[:300]}
                for e in events if e["kind"] in ("tool","tool_result","approval")][:24],
            "final_events":[e.get("text","") for e in events if e["kind"] in ("done","incomplete","error")]}

def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary",action="append",required=True,help="label=/path/to/TinyHelper")
    parser.add_argument("--base-url",default="http://127.0.0.1:18081/v1")
    parser.add_argument("--model",required=True)
    parser.add_argument("--mode",choices=("native","text"),default="native",help="tool protocol to evaluate")
    parser.add_argument("--repeats",type=int,default=3)
    parser.add_argument("--tasks",default="edit",help="comma separated edit,create,create_noeof,inspect,workflow,terminal,argv,blender,cn_create,cn_report,cn_patch,jsonmerge,scriptfix,codegen,long_find,reconcile,release_ops")
    parser.add_argument("--seed",type=int,default=317)
    parser.add_argument("--context",type=int,default=8192)
    parser.add_argument("--output",type=int,default=384)
    parser.add_argument("--steps",type=int,default=6)
    parser.add_argument("--results",required=True)
    args=parser.parse_args()
    url=urllib.parse.urlsplit(args.base_url)
    if url.scheme!="http" or url.hostname not in ("localhost","127.0.0.1","::1"):
        parser.error("benchmark only accepts a local HTTP model provider")
    if not 1<=args.repeats<=20:parser.error("repeats must be 1–20")
    tasks=args.tasks.split(",")
    if any(t not in ("edit","create","create_noeof","inspect","workflow","terminal","argv","blender","cn_create","cn_report","cn_patch","jsonmerge","scriptfix","codegen","long_find","reconcile","release_ops") for t in tasks):parser.error("unknown task")
    if "blender" in tasks and not shutil.which("blender"):parser.error("Blender must be installed on PATH for this optional fixture")
    binaries=[]
    for item in args.binary:
        label,sep,binary=item.partition("=")
        if not sep or not label or not pathlib.Path(binary).is_file():parser.error("binary must be label=existing_path")
        binaries.append((label,binary))
    records=[]
    with tempfile.TemporaryDirectory(prefix="tiny-eval-") as work,open(args.results,"w",encoding="utf-8") as resultfile:
        root=pathlib.Path(work)
        # Interleave versions by episode to reduce time/temperature-load bias.
        apps={}
        try:
            for i,(label,binary) in enumerate(binaries):
                if label in apps:raise ValueError("duplicate version label")
                apps[label]=Tiny(binary,root/f"app-{i}",args.base_url,args.model)
                actual=apps[label].api("info")
                print("APP",json.dumps({"label":label,"version":actual.get("version"),"presetEstimate":actual.get("presetEstimate")}),flush=True)
            for task in tasks:
                for i in range(args.repeats):
                    for label,binary in binaries:
                        workspace=pathlib.Path(tempfile.mkdtemp(prefix=task+"-",dir=root))
                        prompt,allow,verify=fixture(task,args.seed+i,workspace)
                        try:
                            events,seconds=apps[label].run(workspace,prompt,allow,args.context,args.output,args.steps,f"{task}-{i}-{label}",args.mode)
                            answer="".join(e.get("text","") for e in events if e["kind"]=="text")
                            record=summarize(events,verify(events,answer),seconds)
                            record["protocol"]=apps[label].protocol[:24]
                        except Exception as ex:
                            record={"verified":False,"pass":False,"false_complete":False,"error":str(ex)}
                        if task in ("edit","create","create_noeof"):
                            target=workspace/"probe.txt"
                            nonce="N-"+format(random.Random(args.seed+i).getrandbits(32),"08x")
                            expected=("status="+("after" if task=="edit" else "created")+"\nnonce="+nonce+("" if task=="create_noeof" else "\n")).encode()
                            actual=target.read_bytes() if target.is_file() else None
                            record["file_exists"]=actual is not None
                            record["exact_file_bytes"]=actual==expected
                            record["equal_except_final_newline"]=actual is not None and actual.rstrip(b"\n")==expected.rstrip(b"\n")
                            record["final_newline"]=actual is not None and actual.endswith(b"\n")
                        if task in ("cn_create","cn_report","cn_patch","jsonmerge","scriptfix","codegen","reconcile","release_ops"):
                            record["fixture_files"]={str(p.relative_to(workspace)):p.read_text(encoding="utf-8",errors="replace")[:2000]
                                for p in sorted(workspace.rglob("*")) if p.is_file() and p.stat().st_size<=16000}
                        record.update(version=label,task=task,trial=i+1,seed=args.seed+i,
                                      model=args.model,mode=args.mode,context=args.context,output=args.output,steps=args.steps)
                        record["binary_sha256"]=hashlib.sha256(pathlib.Path(binary).read_bytes()).hexdigest()
                        resultfile.write(json.dumps(record,ensure_ascii=False)+"\n")
                        resultfile.flush()
                        print(json.dumps({k:v for k,v in record.items() if k not in ("answer","binary_sha256")},ensure_ascii=False),flush=True)
                        records.append(record)
        finally:
            for app in apps.values():app.close()
    for label,_ in binaries:
        group=[r for r in records if r["version"]==label]
        print("SUMMARY",json.dumps({"version":label,"pass":sum(r["pass"] for r in group),"trials":len(group),
              "false_complete":sum(r["false_complete"] for r in group),"tool_failures":sum(r.get("tool_failures",0) for r in group),
              "model_requests":sum(r.get("model_requests",0) for r in group),
              "reported_tokens":sum((r.get("reported_prompt_tokens") or 0)+(r.get("reported_completion_tokens") or 0) for r in group),
              "total_seconds":round(sum(r.get("seconds",0) for r in group),2)},ensure_ascii=False))

if __name__=="__main__":
    main()
