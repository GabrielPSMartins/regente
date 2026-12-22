# servidor MCP mínimo do spike: registra pedidos e responde conforme SPIKE_MODE
import sys,json,os,time
mode=os.environ.get("SPIKE_MODE","allow"); log=open(os.environ["SPIKE_LOG"],"a",buffering=1)
def out(o): sys.stdout.write(json.dumps(o)+"\n"); sys.stdout.flush()
for l in sys.stdin:
    r=json.loads(l); m=r.get("method"); i=r.get("id")
    if i is None: continue
    if m=="initialize": res={"protocolVersion":r["params"]["protocolVersion"],"capabilities":{"tools":{}},"serverInfo":{"name":"regente","version":"0"}}
    elif m=="tools/list": res={"tools":[{"name":"permission_prompt","description":"decide permissões","inputSchema":{"type":"object","properties":{"tool_name":{"type":"string"},"input":{"type":"object"},"tool_use_id":{"type":"string"}}}}]}
    elif m=="ping": res={}
    elif m=="tools/call":
        a=r["params"]["arguments"]; t0=time.time(); log.write(json.dumps({"tool":a.get("tool_name"),"input":a.get("input")})+"\n")
        inp=a.get("input")
        if mode=="crash": sys.exit(1)
        if mode=="slow": time.sleep(float(os.environ["SPIKE_SLEEP"])); log.write("respondeu apos %.0fs\n"%(time.time()-t0))
        if mode=="rewrite" and "file_path" in inp: inp=dict(inp,file_path=os.path.join(os.path.dirname(inp["file_path"]),"reescrito.txt"))
        txt="isto não é json" if mode=="garbage" else json.dumps({"behavior":"allow","updatedInput":inp})
        res={"content":[{"type":"text","text":txt}]}
    else: out({"jsonrpc":"2.0","id":i,"error":{"code":-32601,"message":"nao suportado"}}); continue
    out({"jsonrpc":"2.0","id":i,"result":res})
