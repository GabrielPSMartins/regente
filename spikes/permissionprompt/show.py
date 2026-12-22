import json,sys
import os
n=sys.argv[1]; b=os.environ["SPIKE_DIR"]+"/"+n
print("=====",n,open(b+".err").read().strip()[-300:])
for l in open(b+".jsonl"):
    o=json.loads(l); t=o["type"]
    if t=="system" and o.get("subtype")=="init": print("init tools",o["tools"],"mcp",o["mcp_servers"],o["permissionMode"])
    elif t=="system" and o.get("subtype")=="permission_denied": print("  DENIED",str(o)[:300])
    elif t=="assistant":
        for c in o["message"]["content"]:
            if c["type"]=="tool_use": print("  USE",c["name"],json.dumps(c["input"])[:160])
            elif c["type"]=="text": print("  TXT",c["text"][:200].replace("\n"," "))
    elif t=="user":
        for c in o["message"]["content"]:
            if isinstance(c,dict) and c.get("type")=="tool_result": print("  RES",c.get("is_error"),str(c["content"])[:220].replace("\n"," "))
    elif t=="result": print("result",o["subtype"],o["num_turns"],"US$",round(o["total_cost_usd"],4))
print("aprovador:"); print(open(b+".log").read())
